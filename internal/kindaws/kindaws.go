// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package kindaws runs the kind-aws command line: create (a shared cluster
// for the local mode), kubeconfig, and the services layer's install and
// uninstall (the RDS, ElastiCache and MSK stand-ins, as an instance in a
// namespace). Like kind-compose, the CLI is the whole interface; kind-aws's
// packages are its own.
package kindaws

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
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

// CLI runs one kind-aws binary.
type CLI struct {
	// Bin is the binary: a path, or a name looked up on PATH.
	Bin string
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
	cmd := exec.CommandContext(ctx, c.Bin, "kubeconfig", "-c", config) //nolint:gosec // the configured kind-aws binary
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

// stream runs kind-aws, handing every line of its output to line, and
// returns its error with the last lines it wrote.
func (c CLI) stream(ctx context.Context, line func(string), args ...string) error {
	cmd := exec.CommandContext(ctx, c.Bin, args...) //nolint:gosec // the configured kind-aws binary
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
