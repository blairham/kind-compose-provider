// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package kindaws runs the kind-aws command line: create (a shared cluster
// for the local mode), kubeconfig, the services layer's install and
// uninstall (the RDS, ElastiCache and MSK stand-ins, as an instance in a
// namespace), and Pod Identity associations (pod-identity create, delete,
// list). Like kind-compose, the CLI is the whole interface; kind-aws's
// packages are its own.
//
// The kind-aws it runs is the one pin/kind-compose.lock pins, through
// `kind-compose plugin exec kind-aws` (Pinned): kind-compose fetches that
// release's signed plugin, verifies it, and runs it as kind-aws's CLI, so no
// kind-aws needs installing. The kind-aws option names a binary instead.
package kindaws

import (
	"bufio"
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// Cluster is where the services go: always an explicit context, and the
// kubeconfig that holds it ("" is KUBECONFIG's files, else ~/.kube/config).
type Cluster struct {
	Kubeconfig string
	Context    string
}

func (c Cluster) args() []string {
	a := []string{"-context", c.Context}
	if c.Kubeconfig != "" {
		a = append(a, "-kubeconfig", c.Kubeconfig)
	}
	return a
}

//go:embed pin/kind-compose.yml pin/kind-compose.lock
var pin embed.FS

// CLI runs one kind-aws: Bin with Args before kind-aws's own, in Dir.
type CLI struct {
	// Bin is the binary: a path, or a name looked up on PATH.
	Bin string
	// Args come before kind-aws's own arguments.
	Args []string
	// Dir is where Bin runs; empty is this process's working directory.
	Dir string
}

// Pinned is the kind-aws the lock pins, run with kindCompose: it writes the
// lock and its kind-compose.yml to dir, from which plugin exec reads them.
func Pinned(dir, kindCompose string) (CLI, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return CLI{}, err
	}
	for _, name := range []string{"kind-compose.yml", "kind-compose.lock"} {
		b, err := pin.ReadFile("pin/" + name)
		if err != nil {
			return CLI{}, err
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			return CLI{}, err
		}
	}
	return CLI{Bin: kindCompose, Args: []string{"plugin", "exec", "kind-aws", "--"}, Dir: dir}, nil
}

// command is kind-aws with args.
func (c CLI) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(
		ctx,
		c.Bin,
		append(append([]string{}, c.Args...), args...)...,
	) //nolint:gosec // the configured kind-aws
	cmd.Dir = c.Dir
	return cmd
}

// Create is `kind-aws create -c <config>`: the cluster when it is missing,
// and its add-ons either way. kind-aws adds the cluster's context to the
// user's kubeconfig and never changes the current one.
func (c CLI) Create(ctx context.Context, config string, line func(string)) error {
	return c.stream(ctx, line, "create", "-c", config)
}

// Kubeconfig is `kind-aws kubeconfig -c <config>`: the path of kind-aws's own
// kubeconfig for the cluster, whose context is kind-<name>.
func (c CLI) Kubeconfig(ctx context.Context, config string) (string, error) {
	var out, errb bytes.Buffer
	cmd := c.command(ctx, "kubeconfig", "-c", config)
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("kind-aws kubeconfig: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	path := strings.TrimSpace(out.String())
	if path == "" {
		return "", fmt.Errorf("kind-aws kubeconfig printed no path")
	}
	return path, nil
}

// ServicesInstall is `kind-aws services install`: the file's rds, elasticache
// and msk sections as the instance in namespace, waited for until ready.
func (c CLI) ServicesInstall(ctx context.Context, cl Cluster, namespace, file string, line func(string)) error {
	args := append([]string{"services", "install"}, cl.args()...)
	return c.stream(ctx, line, append(args, "-namespace", namespace, "-f", file)...)
}

// ServicesUninstall is `kind-aws services uninstall`: the instance's CoreDNS
// section, objects and volumes. It is safe on a namespace with no instance.
func (c CLI) ServicesUninstall(ctx context.Context, cl Cluster, namespace string, line func(string)) error {
	args := append([]string{"services", "uninstall"}, cl.args()...)
	return c.stream(ctx, line, append(args, "-namespace", namespace)...)
}

// Association is a Pod Identity association as kind-aws pod-identity list
// -json describes it (the EKS API's shape).
type Association struct {
	Namespace      string `json:"namespace"`
	ServiceAccount string `json:"serviceAccount"`
	RoleARN        string `json:"roleArn"`
	AssociationID  string `json:"associationId"`
	Runtime        bool   `json:"runtime"`
}

// podIdentity is kind-aws's Pod Identity command.
const podIdentity = "pod-identity"

// ErrNoPodIdentity is a cluster without kind-aws's Pod Identity: not one
// kind-aws create made (EKS, a plain cluster), or one an older kind-aws
// installed.
var ErrNoPodIdentity = errors.New("no kind-aws Pod Identity")

// PodIdentityList is `kind-aws pod-identity list -json`, only namespace's
// associations unless it is empty. A cluster without kind-aws's Pod
// Identity is ErrNoPodIdentity, wrapped with what kind-aws said.
func (c CLI) PodIdentityList(ctx context.Context, cl Cluster, namespace string) ([]Association, error) {
	args := append([]string{podIdentity, "list"}, cl.args()...)
	args = append(args, "-json")
	if namespace != "" {
		args = append(args, "-namespace", namespace)
	}
	var out, errb bytes.Buffer
	cmd := c.command(ctx, args...)
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if strings.Contains(msg, ErrNoPodIdentity.Error()) {
			return nil, fmt.Errorf("%w: %s", ErrNoPodIdentity, msg)
		}
		return nil, fmt.Errorf("kind-aws %s: %w: %s", strings.Join(args, " "), err, msg)
	}
	var list struct {
		Associations []Association `json:"associations"`
	}
	if err := json.Unmarshal(out.Bytes(), &list); err != nil {
		return nil, fmt.Errorf("kind-aws pod-identity list: %w", err)
	}
	return list.Associations, nil
}

// PodIdentityCreate is `kind-aws pod-identity create -f <file>`: the one
// association the file declares, in kind-aws.yml's podIdentity: shape.
func (c CLI) PodIdentityCreate(ctx context.Context, cl Cluster, file string, line func(string)) error {
	args := append([]string{podIdentity, "create"}, cl.args()...)
	return c.stream(ctx, line, append(args, "-f", file)...)
}

// PodIdentityDelete is `kind-aws pod-identity delete -association-id <id>`.
func (c CLI) PodIdentityDelete(ctx context.Context, cl Cluster, id string, line func(string)) error {
	args := append([]string{podIdentity, "delete"}, cl.args()...)
	return c.stream(ctx, line, append(args, "-association-id", id)...)
}

// stream runs kind-aws, handing every line of its output to line, and
// returns its error with the last lines it wrote.
func (c CLI) stream(ctx context.Context, line func(string), args ...string) error {
	cmd := c.command(ctx, args...)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	var tail []string
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			if tail = append(tail, sc.Text()); len(tail) > 10 {
				tail = tail[1:]
			}
			if line != nil {
				line(sc.Text())
			}
		}
		_, _ = io.Copy(io.Discard, pr) //nolint:errcheck // draining a pipe whose writer is closing
	}()
	err := cmd.Run()
	_ = pw.Close() //nolint:errcheck // a pipe writer's Close never fails
	wg.Wait()
	if err != nil {
		return fmt.Errorf("kind-aws %s: %w\n%s", strings.Join(args, " "), err, strings.Join(tail, "\n"))
	}
	return nil
}
