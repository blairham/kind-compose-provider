// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package services

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

const (
	cfgEndpoint = "clustercfg.orders.abc123.use1.cache.amazonaws.com"
	node1       = "orders-0001-001.orders.abc123.use1.cache.amazonaws.com"
	node2       = "orders-0002-001.orders.abc123.use1.cache.amazonaws.com"
	clusterCA   = "-----BEGIN CERTIFICATE-----\nCA\n"
)

// clusterInstance is what kind-aws records for a cluster-mode group of two
// shards, plus another group's node, which is not this one's, and static keys
// for the app entry when keys is set.
func clusterInstance(t *testing.T, keys bool) *Instance {
	t.Helper()
	objs := []runtime.Object{
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: StateConfigMap, Namespace: "chaos-1"},
			Data: map[string]string{"endpoints": strings.Join([]string{
				cfgEndpoint + " elasticache-orders",
				node2 + " elasticache-orders-1.elasticache-orders-nodes",
				node1 + " elasticache-orders-0.elasticache-orders-nodes",
				"other-0001-001.other.abc123.use1.cache.amazonaws.com elasticache-other-0.elasticache-other-nodes",
				"b-1.orders.abc123.c2.kafka.us-east-1.amazonaws.com msk-orders-b-1",
			}, "\n")},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: CASecret, Namespace: "chaos-1"},
			Data:       map[string][]byte{"ca.crt": []byte(clusterCA)},
		},
	}
	if keys {
		objs = append(objs, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: IAMKeysSecret, Namespace: "chaos-1"},
			Data: map[string][]byte{
				"chaos-1.app.AWS_ACCESS_KEY_ID":     []byte("AKIAKINDAWSAPP"),
				"chaos-1.app.AWS_SECRET_ACCESS_KEY": []byte("app-secret"),
				"chaos-1.web.AWS_ACCESS_KEY_ID":     []byte("AKIAKINDAWSWEB"),
				"chaos-1.web.AWS_SECRET_ACCESS_KEY": []byte("web-secret"),
			},
		})
	}
	in, err := ReadInstance(t.Context(), fake.NewClientset(objs...), "chaos-1")
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func endpointsOf(t *testing.T, config string, in *Instance) (map[string]string, error) {
	t.Helper()
	c, err := ReadConfig(writeConfig(t, config))
	if err != nil {
		t.Fatal(err)
	}
	return Endpoints(c, in)
}

// A cluster-mode group is bootstrapped at its configuration endpoint's name,
// in cluster mode, with every one of its nodes mapped to its pod (#60).
func TestClusterModeEndpoints(t *testing.T) {
	t.Setenv("KCP_TEST_CLUSTER_TOKEN", "cluster-token")
	eps, err := endpointsOf(t, `
elasticache:
  - primaryEndpoint: ""
    clusterMode: enabled
    configurationEndpoint: `+cfgEndpoint+`
    transitEncryptionEnabled: true
    authToken: ${KCP_TEST_CLUSTER_TOKEN}
`, clusterInstance(t, false))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"redis":         cfgEndpoint + ":6379",
		"redis.cluster": "true",
		"redis.node_map": cfgEndpoint + "=chaos-1/elasticache-orders," +
			node1 + "=chaos-1/elasticache-orders-0.elasticache-orders-nodes," +
			node2 + "=chaos-1/elasticache-orders-1.elasticache-orders-nodes",
		"redis.tls":      "true",
		"redis.tls_ca":   clusterCA,
		"redis.password": "cluster-token",
	}
	for k, v := range want {
		if eps[k] != v {
			t.Errorf("%s = %q, want %q", k, eps[k], v)
		}
	}
	if len(eps) != len(want) {
		t.Errorf("endpoints %v; want exactly %v (no tls_server_name: each node's own name is checked)", eps, want)
	}
}

func TestClusterModeRefusals(t *testing.T) {
	for name, tc := range map[string]struct{ config, want string }{
		"no configuration endpoint": {
			"elasticache:\n  - primaryEndpoint: x\n    clusterMode: enabled\n", "no configurationEndpoint",
		},
		"one the instance does not rewrite": {
			"elasticache:\n  - primaryEndpoint: x\n    clusterMode: enabled\n" +
				"    configurationEndpoint: clustercfg.gone.abc123.use1.cache.amazonaws.com\n", "rewrite no",
		},
	} {
		if _, err := endpointsOf(
			t,
			tc.config,
			clusterInstance(t, false),
		); err == nil ||
			!strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	// A configuration endpoint with no nodes under its domain.
	in := clusterInstance(t, false)
	in.Services = map[string]string{cfgEndpoint: "elasticache-orders"}
	_, err := endpointsOf(t, "elasticache:\n  - primaryEndpoint: x\n    clusterMode: enabled\n"+
		"    configurationEndpoint: "+cfgEndpoint+"\n", in)
	if err == nil || !strings.Contains(err.Error(), "no nodes") {
		t.Errorf("no nodes: %v", err)
	}
}

const iamMSK = `
region: eu-west-1
podIdentity:
  - namespace: shop
    serviceAccount: web
    roleArn: arn:aws:iam::111122223333:role/web
    s3: {buckets: [b]}
  - namespace: shop
    serviceAccount: app
    roleArn: arn:aws:iam::111122223333:role/app
    msk: {statements: []}
msk:
  - clusterName: orders
    brokers: [b-1.orders.abc123.c2.kafka.us-east-1.amazonaws.com]
    clientAuthentication:
      sasl: {iam: true}
`

// An MSK cluster with IAM is driven on 9098 with AWS_MSK_IAM, signing with the
// static keys of the first entry that grants msk, in the config's region.
func TestMSKIAMEndpoints(t *testing.T) {
	eps, err := endpointsOf(t, iamMSK, clusterInstance(t, true))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"kafka":                       "b-1.orders.abc123.c2.kafka.us-east-1.amazonaws.com:9098",
		"kafka.broker_map":            "b-1.orders.abc123.c2.kafka.us-east-1.amazonaws.com=chaos-1/msk-orders-b-1",
		"kafka.tls":                   "true",
		"kafka.tls_ca":                clusterCA,
		"kafka.sasl_mechanism":        "AWS_MSK_IAM",
		"kafka.aws_access_key_id":     "AKIAKINDAWSAPP",
		"kafka.aws_secret_access_key": "app-secret",
		"kafka.aws_region":            "eu-west-1",
	}
	for k, v := range want {
		if eps[k] != v {
			t.Errorf("%s = %q, want %q", k, eps[k], v)
		}
	}
	if len(eps) != len(want) {
		t.Errorf("endpoints %v; want exactly %v", eps, want)
	}
	noRegion, err := endpointsOf(t, strings.Replace(iamMSK, "region: eu-west-1\n", "", 1), clusterInstance(t, true))
	if err != nil || noRegion["kafka.aws_region"] != "us-east-1" {
		t.Errorf("default region: %q, %v", noRegion["kafka.aws_region"], err)
	}
}

func TestMSKIAMRefusals(t *testing.T) {
	if _, err := endpointsOf(t, iamMSK, clusterInstance(t, false)); err == nil ||
		!strings.Contains(err.Error(), "holds no keys for chaos-1.app") {
		t.Errorf("no static keys: %v", err)
	}
	noGrant := strings.Replace(iamMSK, "    msk: {statements: []}\n", "", 1)
	if _, err := endpointsOf(t, noGrant, clusterInstance(t, true)); err == nil ||
		!strings.Contains(err.Error(), "no podIdentity entry grants msk") {
		t.Errorf("no msk grant: %v", err)
	}
}

// A cluster with SCRAM and IAM both is driven by SCRAM, as before IAM was read.
func TestSCRAMBeforeIAM(t *testing.T) {
	both := strings.Replace(
		iamMSK,
		"sasl: {iam: true}",
		"sasl: {iam: true, scram: true}\n    scramSecrets: [{username: u, password: p}]",
		1,
	)
	eps, err := endpointsOf(t, both, clusterInstance(t, true))
	if err != nil || eps["kafka.sasl_mechanism"] != "SCRAM-SHA-512" || eps["kafka.aws_access_key_id"] != "" {
		t.Errorf("both: %v, %v", eps, err)
	}
}
