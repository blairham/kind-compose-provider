// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package kc runs the kind-compose command line: up, down and describe. The
// provider never links kind-compose's code; the CLI and describe's JSON are
// the whole interface, so any kind-compose with describe works.
package kc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// Description is `kind-compose describe`'s JSON.
type Description struct {
	Project    string `json:"project"`
	Target     string `json:"target"`
	TargetType string `json:"targetType"`
	Cluster    string `json:"cluster"`
	Kubeconfig string `json:"kubeconfig"`
	Context    string `json:"context"`
	Namespace  string `json:"namespace"`
	// Host is the real cluster under a vcluster (kind-compose's
	// isolation: vcluster); nil otherwise. Kubeconfig and Context are then
	// the vcluster's.
	Host     *Host     `json:"host,omitempty"`
	Services []Service `json:"services"`
}

// Host is the cluster a vcluster runs in.
type Host struct {
	Kubeconfig string `json:"kubeconfig"`
	Context    string `json:"context"`
	Namespace  string `json:"namespace"`
}

// TargetTypeKind is a kind cluster kind-compose manages; anything else is an
// existing cluster reached through a kube context.
const TargetTypeKind = "kind"

// Service is one service of a Description.
type Service struct {
	Controller    *Controller       `json:"controller,omitempty"`
	MatchLabels   map[string]string `json:"matchLabels"`
	Name          string            `json:"name"`
	LabelSelector string            `json:"labelSelector"`
	Container     string            `json:"container"`
	Ports         []Port            `json:"ports,omitempty"`
	Replicas      int               `json:"replicas"`
}

// Controller is the workload that runs a service's pods.
type Controller struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// Port is a container port a service declares.
type Port struct {
	Protocol string `json:"protocol"`
	Port     int32  `json:"port"`
}

// Project names a kind-compose project: the global options every command
// takes, written as kind-compose spells them.
type Project struct {
	Name   string
	Dir    string
	Config string
	Target string
	Files  []string
}

func (p Project) args() []string {
	var a []string
	if p.Dir != "" {
		a = append(a, "--project-directory", p.Dir)
	}
	if p.Config != "" {
		a = append(a, "--config", p.Config)
	}
	for _, f := range p.Files {
		a = append(a, "--file", f)
	}
	if p.Target != "" {
		a = append(a, "--target", p.Target)
	}
	if p.Name != "" {
		a = append(a, "--project-name", p.Name)
	}
	return a
}

// CLI runs one kind-compose binary.
type CLI struct {
	// Bin is the binary: a path, or a name looked up on PATH.
	Bin string
	// Env is added to this process's environment for every run.
	Env []string
}

// Up is `kind-compose up -d --wait`. Every output line goes to line.
func (c CLI) Up(ctx context.Context, p Project, line func(string)) error {
	return c.stream(ctx, line, append(p.args(), "up", "--detach", "--wait")...)
}

// Down is `kind-compose down -v --rmi local`: the project, its volumes and
// the images it built. Every run is its own project, so its built images are
// its own too, and would pile up otherwise. On a shared kind cluster or a
// context target, the cluster itself stays.
func (c CLI) Down(ctx context.Context, p Project, line func(string)) error {
	return c.stream(ctx, line, append(p.args(), "down", "--volumes", "--rmi", "local")...)
}

// Describe is `kind-compose describe`.
func (c CLI) Describe(ctx context.Context, p Project) (*Description, error) {
	var out, errb bytes.Buffer
	cmd := exec.CommandContext(
		ctx,
		c.Bin,
		append(p.args(), "describe")...,
	) //nolint:gosec // the configured kind-compose binary
	c.env(cmd)
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("kind-compose describe: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	var d Description
	if err := json.Unmarshal(out.Bytes(), &d); err != nil {
		return nil, fmt.Errorf("kind-compose describe: unreadable output (a kind-compose without describe?): %w", err)
	}
	if d.Context == "" || d.Namespace == "" {
		return nil, errors.New("kind-compose describe: no context or namespace in its output")
	}
	return &d, nil
}

// env gives cmd this process's environment and Env.
func (c CLI) env(cmd *exec.Cmd) {
	if len(c.Env) > 0 {
		cmd.Env = append(os.Environ(), c.Env...)
	}
}

// stream runs kind-compose, handing every line of its output to line, and
// returns its error with the last lines it wrote.
func (c CLI) stream(ctx context.Context, line func(string), args ...string) error {
	cmd := exec.CommandContext(ctx, c.Bin, args...) //nolint:gosec // the configured kind-compose binary
	c.env(cmd)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	tail := &lastLines{n: 10}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			tail.add(sc.Text())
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
		return fmt.Errorf("kind-compose %s: %w\n%s", strings.Join(args, " "), err, tail)
	}
	return nil
}

type lastLines struct {
	lines []string
	n     int
}

func (l *lastLines) add(s string) {
	l.lines = append(l.lines, s)
	if len(l.lines) > l.n {
		l.lines = l.lines[1:]
	}
}

func (l *lastLines) String() string { return strings.Join(l.lines, "\n") }

// Config is `kind-compose config`: the project's compose model, resolved as
// docker compose resolves it, as YAML.
func (c CLI) Config(ctx context.Context, p Project) ([]byte, error) {
	var out, errb bytes.Buffer
	cmd := exec.CommandContext(
		ctx,
		c.Bin,
		append(p.args(), "config")...,
	) //nolint:gosec // the configured kind-compose binary
	c.env(cmd)
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("kind-compose config: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	return out.Bytes(), nil
}
