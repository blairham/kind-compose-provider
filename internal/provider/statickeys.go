// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"sigs.k8s.io/yaml"

	"github.com/blairham/kind-compose-provider/pkg/services"
)

// On a host without kind-aws's Pod Identity (a plain cluster, or EKS), kind-aws
// gives each podIdentity: entry static keys instead, in the run's kind-aws-iam
// Secret (<namespace>.<serviceAccount>.AWS_ACCESS_KEY_ID and
// .AWS_SECRET_ACCESS_KEY), made by the same up that starts the project. The
// project cannot name them (the namespace is the run's), so the run gets a
// compose override, layered last, that hands each service running as an
// entry's ServiceAccount its keys (x-kind-compose secretEnv, kind-compose
// v0.9.0) and the run's STS and S3 endpoints and region.

// iamKeysSecret is kind-aws's Secret of a services instance's static keys.
const iamKeysSecret = "kind-aws-iam"

// servicesKeys is what of a services config decides the static keys: kind-aws
// makes them only with s3: or an RDS instance with IAM authentication.
type servicesKeys struct {
	S3 *struct {
		Port int `json:"port"`
	} `json:"s3"`
	Region string    `json:"region"`
	RDS    []rdsKeys `json:"rds"`
}

// rdsKeys is what of an RDS instance decides the static keys.
type rdsKeys struct {
	IAM bool `json:"iamDatabaseAuthenticationEnabled"`
}

// readServicesKeys reads path's servicesKeys, with kind-aws's defaults, and
// whether kind-aws makes any keys from it.
func readServicesKeys(path string) (servicesKeys, bool, error) {
	var f servicesKeys
	b, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return f, false, err
	}
	if err := yaml.Unmarshal(b, &f); err != nil {
		return f, false, fmt.Errorf("%s: %w", path, err)
	}
	if f.Region == "" {
		f.Region = "us-east-1"
	}
	if f.S3 != nil && f.S3.Port == 0 {
		f.S3.Port = 8333
	}
	return f, f.S3 != nil || slices.ContainsFunc(f.RDS, func(r rdsKeys) bool { return r.IAM }), nil
}

// staticKeysOverride is the compose override for the project model (as
// `kind-compose config` prints it): each service whose x-kind-compose
// serviceAccount is an entry's gets its keys by secretEnv, beside the rest of
// its own x-kind-compose, and AWS_ENDPOINT_URL_STS, AWS_ENDPOINT_URL_S3 (with
// s3:) and AWS_REGION, each only where the service does not set it. ns is the
// run's namespace. It returns nil when no service runs as an entry's.
func staticKeysOverride(model []byte, as []services.Association, ns string, f servicesKeys) ([]byte, error) {
	var m struct {
		Services map[string]struct {
			Environment map[string]any `json:"environment"`
			Ext         map[string]any `json:"x-kind-compose"`
		} `json:"services"`
	}
	if err := yaml.Unmarshal(model, &m); err != nil {
		return nil, fmt.Errorf("kind-compose config: %w", err)
	}
	sas := map[string]bool{}
	for _, a := range as {
		sas[a.ServiceAccount()] = true
	}
	env := map[string]string{
		"AWS_ENDPOINT_URL_STS": "http://sts." + ns + ".svc.cluster.local",
		"AWS_REGION":           f.Region,
	}
	if f.S3 != nil {
		env["AWS_ENDPOINT_URL_S3"] = fmt.Sprintf("http://s3.%s.svc.cluster.local:%d", ns, f.S3.Port)
	}
	out := map[string]any{}
	for name, s := range m.Services {
		sa, _ := s.Ext["serviceAccount"].(string) //nolint:errcheck // absent: not an entry's
		if sas[sa] {
			out[name] = serviceKeys(s.Environment, s.Ext, ns+"."+sa+".", env)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return yaml.Marshal(map[string]any{"services": out})
}

// serviceKeys is one service's override: its own x-kind-compose with the keys
// (prefix names them in kind-aws-iam) added to its secretEnv, and env, each
// only where the service does not set the name already.
func serviceKeys(environment, own map[string]any, prefix string, env map[string]string) map[string]any {
	ext := maps.Clone(own)
	secretEnv := map[string]any{}
	if prev, ok := ext["secretEnv"].(map[string]any); ok {
		secretEnv = maps.Clone(prev)
	}
	for _, k := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"} {
		_, inEnv := environment[k]
		if _, set := secretEnv[k]; !inEnv && !set {
			secretEnv[k] = map[string]string{"secret": iamKeysSecret, "key": prefix + k}
		}
	}
	ext["secretEnv"] = secretEnv
	svcEnv := map[string]string{}
	for k, v := range env {
		if _, set := environment[k]; !set {
			svcEnv[k] = v
		}
	}
	svc := map[string]any{"x-kind-compose": ext}
	if len(svcEnv) > 0 {
		svc["environment"] = svcEnv
	}
	return svc
}

// staticKeys layers the run's static keys override over its project, when any
// service runs as an entry's ServiceAccount: it reads the project's model
// through kind-compose, writes runs/<run id>.static-keys.yaml, adds it to the
// run's compose files last and records that.
func (p *Provider) staticKeys(
	ctx context.Context,
	runID string,
	rec *record,
	o options,
	as []services.Association,
) error {
	f, makes, err := readServicesKeys(o.services)
	if err != nil || !makes {
		return err
	}
	run, err := p.kcFor(rec.Bin, runID, rec.Mode)
	if err != nil {
		return err
	}
	model, err := run.Config(ctx, rec.Project)
	if err != nil {
		return err
	}
	b, err := staticKeysOverride(model, as, rec.Mode.Name, f)
	if err != nil || b == nil {
		return err
	}
	path, err := p.runFile(runID, staticKeysSuffix)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return err
	}
	rec.Project.Files = append(rec.Project.Files, path)
	return p.saveRecord(runID, *rec)
}

// staticKeysSuffix is the run file of the static keys override.
const staticKeysSuffix = ".static-keys.yaml"
