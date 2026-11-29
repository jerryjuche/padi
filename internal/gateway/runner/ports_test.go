package runner

import (
	"encoding/json"
	"strings"
	"testing"
)

// sessionBody is the exact host config a session container would submit.
func sessionBody(t *testing.T, spec ContainerSpec) map[string]any {
	t.Helper()
	r := &Runner{Cfg: Config{Image: "sandbox-agent-session:test", MemoryMB: 256, CPUs: 1, Pids: 128}}
	return r.hardenedSpec(spec).body()
}

func hostConfig(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	host, ok := body["HostConfig"].(map[string]any)
	if !ok {
		t.Fatal("body has no HostConfig")
	}
	return host
}

// TestSessionContainerPublishesNoHostPorts is the shared-host guarantee: the
// session container must never bind 0.0.0.0, so the gateway reaches it on the
// session network instead.
func TestSessionContainerPublishesNoHostPorts(t *testing.T) {
	body := sessionBody(t, ContainerSpec{
		Name: "padi-task-abc", Image: "sandbox-agent-session:test",
		Binds:   []string{"/srv/agent/workspaces/abc/repo:/workspace"},
		Network: "agent-session-net", ExposePort: "4096/tcp",
	})
	host := hostConfig(t, body)
	if _, ok := host["PublishAllPorts"]; ok {
		t.Fatal("PublishAllPorts must never be sent to Docker")
	}
	if _, ok := host["PortBindings"]; ok {
		t.Fatalf("session container must not publish host ports: %+v", host["PortBindings"])
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "0.0.0.0") {
		t.Fatalf("container body contains a wildcard bind: %s", raw)
	}
}

// TestExplicitPublishBindsLoopbackOnly covers the fallback mode: even when a
// caller asks for a host port, the binding is loopback and never wildcard.
func TestExplicitPublishBindsLoopbackOnly(t *testing.T) {
	body := sessionBody(t, ContainerSpec{
		Name: "padi-task-abc", Image: "sandbox-agent-session:test",
		Network: "agent-session-net", ExposePort: "4096/tcp", PublishPorts: true,
	})
	host := hostConfig(t, body)
	bindings, ok := host["PortBindings"].(map[string]any)
	if !ok {
		t.Fatal("explicit publish must emit PortBindings")
	}
	rows, ok := bindings["4096/tcp"].([]map[string]string)
	if !ok || len(rows) != 1 {
		t.Fatalf("unexpected bindings: %#v", bindings["4096/tcp"])
	}
	if rows[0]["HostIp"] != "127.0.0.1" {
		t.Fatalf("HostIp=%q want 127.0.0.1", rows[0]["HostIp"])
	}
	if _, ok := host["PublishAllPorts"]; ok {
		t.Fatal("PublishAllPorts must never be sent to Docker")
	}
}
