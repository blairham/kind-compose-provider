// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package vcluster

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"
	"k8s.io/streaming/pkg/httpstream"
)

// Forward is the vcluster's API on 127.0.0.1, port-forwarded through the
// host's API server to its control plane pod. client-go's PortForwarder ends
// for good when its connection drops, which a long run under load sees; this
// one opens a new connection, to the pod as it is now, for the next client
// that connects, so a dropped forward costs one request, not the run.
type Forward struct {
	listener net.Listener
	conn     httpstream.Connection
	dial     func(ctx context.Context) (httpstream.Connection, error)
	done     chan struct{}
	port     int
	nextID   int
	mu       sync.Mutex
}

// NewForward listens on 127.0.0.1:port (0 picks one) and forwards every
// connection to the vcluster's control plane pod (<name>-0) in its host
// namespace, until Close.
func NewForward(ctx context.Context, rc *rest.Config, s Spec, port int) (*Forward, error) {
	cs, err := kubernetes.NewForConfig(rc)
	if err != nil {
		return nil, err
	}
	transport, upgrader, err := spdy.RoundTripperFor(rc)
	if err != nil {
		return nil, err
	}
	pod := s.Name + "-0"
	f := &Forward{done: make(chan struct{})}
	f.dial = func(ctx context.Context) (httpstream.Connection, error) {
		p, gerr := cs.CoreV1().Pods(s.Namespace).Get(ctx, pod, metav1.GetOptions{})
		if gerr != nil {
			return nil, fmt.Errorf("vcluster %s: control plane pod: %w", s.Name, gerr)
		}
		if p.Status.Phase != corev1.PodRunning {
			return nil, fmt.Errorf("vcluster %s: control plane pod %s is %s", s.Name, pod, p.Status.Phase)
		}
		u := cs.CoreV1().RESTClient().Post().Resource("pods").Namespace(s.Namespace).Name(pod).
			SubResource("portforward").URL()
		d := spdy.NewDialerForStreaming(upgrader, &http.Client{Transport: transport}, http.MethodPost, u)
		c, _, derr := d.Dial(portforward.PortForwardProtocolV1Name)
		return c, derr
	}
	if f.listener, err = (&net.ListenConfig{}).Listen(
		ctx,
		"tcp",
		net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
	); err != nil {
		return nil, fmt.Errorf("vcluster %s: listening for its API: %w", s.Name, err)
	}
	addr, ok := f.listener.Addr().(*net.TCPAddr)
	if !ok {
		_ = f.listener.Close() //nolint:errcheck // already failing
		return nil, fmt.Errorf("vcluster %s: listening for its API: not a TCP address: %v", s.Name, f.listener.Addr())
	}
	f.port = addr.Port
	go f.serve() //nolint:contextcheck // the forward outlives the call that opened it; Close ends it
	return f, nil
}

// Port is the local port the vcluster's API is on.
func (f *Forward) Port() int { return f.port }

// Close stops listening and drops the connection to the pod.
func (f *Forward) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	select {
	case <-f.done:
		return
	default:
	}
	close(f.done)
	_ = f.listener.Close() //nolint:errcheck // closing
	if f.conn != nil {
		_ = f.conn.Close() //nolint:errcheck // closing
	}
}

func (f *Forward) serve() {
	for {
		c, err := f.listener.Accept()
		if err != nil {
			return
		}
		go f.handle(c)
	}
}

// connection is the live connection to the pod, opened again once it closed.
func (f *Forward) connection() (httpstream.Connection, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conn != nil {
		select {
		case <-f.conn.CloseChan():
			f.conn = nil
		default:
		}
	}
	if f.conn == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		c, err := f.dial(ctx)
		if err != nil {
			return nil, 0, err
		}
		f.conn = c
	}
	f.nextID++
	return f.conn, f.nextID, nil
}

// handle carries one local connection over its own pair of streams, as
// kubectl port-forward does.
func (f *Forward) handle(local net.Conn) {
	defer local.Close() //nolint:errcheck // done with it
	conn, id, err := f.connection()
	if err != nil {
		return
	}
	h := http.Header{}
	h.Set(corev1.StreamType, corev1.StreamTypeError)
	h.Set(corev1.PortHeader, strconv.Itoa(APIPort))
	h.Set(corev1.PortForwardRequestIDHeader, strconv.Itoa(id))
	errStream, err := conn.CreateStream(h)
	if err != nil {
		_ = conn.Close() //nolint:errcheck // a broken connection: the next client opens another
		return
	}
	_ = errStream.Close() //nolint:errcheck // nothing to send on it
	h.Set(corev1.StreamType, corev1.StreamTypeData)
	data, err := conn.CreateStream(h)
	if err != nil {
		_ = conn.Close() //nolint:errcheck // as above
		return
	}
	defer conn.RemoveStreams(errStream, data)
	go func() { _, _ = io.Copy(io.Discard, errStream) }() //nolint:errcheck // the pod's errors end the copy below too
	go func() {
		_, _ = io.Copy(data, local) //nolint:errcheck // either side closing ends it
		_ = data.Close()            //nolint:errcheck // half-close toward the pod
	}()
	back := make(chan struct{})
	go func() {
		_, _ = io.Copy(local, data) //nolint:errcheck // either side closing ends it
		close(back)
	}()
	// The pod's side ending is the end: the local side may half-close
	// first and still be reading the reply.
	select {
	case <-back:
	case <-f.done:
	}
}
