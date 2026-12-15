// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Command kind-compose-provider is chaos-lab's kind-compose provider. Started
// by chaos-lab it serves the provider plugin; run by a person it is a small
// command line (chaos-mesh, version).
package main

import (
	"os"

	"github.com/blairham/kind-compose-provider/command"
)

func main() { os.Exit(command.Main(os.Args[1:])) }
