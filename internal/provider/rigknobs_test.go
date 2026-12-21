// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package provider

import "testing"

// A rig's tls knob reaches the descriptor as http_tls, and its brokers as the
// kafka endpoint, each at its Service in the project's namespace (#59).
func TestRigTLSAndBrokersReachTheDescriptor(t *testing.T) {
	p, _, _ := newTest(t, description("kind"))
	rig := apiRig()
	rig.Knobs["api.tls"] = "true"
	rig.Knobs["db.kafka_broker"] = "true"
	rig.Knobs["api.kafka_broker"] = "true"
	env, err := provisionRig(p, rig, map[string]string{"target": "ephemeral"})
	if err != nil {
		t.Fatal(err)
	}
	if !env.GetComponents()["api"].GetHttpTls() || env.GetComponents()["db"].GetHttpTls() {
		t.Errorf("http_tls: api %v, db %v; want only api", env.GetComponents()["api"].GetHttpTls(),
			env.GetComponents()["db"].GetHttpTls())
	}
	if got, want := env.GetEndpoints()["kafka"], "chaos-abc/api:9092,chaos-abc/db:9092"; got != want {
		t.Errorf("kafka endpoint %q, want %q", got, want)
	}
}

// A rig with no broker hands over no kafka endpoint, and nothing is TLS.
func TestARigWithoutBrokersHasNoKafkaEndpoint(t *testing.T) {
	p, _, _ := newTest(t, description("kind"))
	env, err := provisionRig(p, apiRig(), map[string]string{"target": "ephemeral"})
	if err != nil {
		t.Fatal(err)
	}
	if ep, ok := env.GetEndpoints()["kafka"]; ok {
		t.Errorf("kafka endpoint %q, want none", ep)
	}
	if env.GetComponents()["api"].GetHttpTls() {
		t.Error("api is TLS without the knob")
	}
}

// The run's services (a kind-aws MSK) hand over their own kafka endpoint,
// which replaces the rig's.
func TestServicesKafkaReplacesTheRigs(t *testing.T) {
	o, err := parseOptions(nil, "/work")
	if err != nil {
		t.Fatal(err)
	}
	o.kafkaBrokers = []string{"kafka"}
	env := descriptor(description("kind"), o, "")
	withEndpoints(env, map[string]string{"kafka": "b-1.msk:9096"})
	if got := env.GetEndpoints()["kafka"]; got != "b-1.msk:9096" {
		t.Errorf("kafka endpoint %q, want the services'", got)
	}
}
