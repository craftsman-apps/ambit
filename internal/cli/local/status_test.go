package local

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func statusRig(t *testing.T) *rig {
	r := newRig(t, false)
	r.kind.exists = true
	r.env.Store.Write(State{Name: "ambit", Status: "ready", ContainerID: cid})
	r.env.ContainerRunning = func(string) (bool, error) { return true, nil }
	r.env.PortFree = func(int) bool { return false } // the kind node holds them
	return r
}

func TestReadStatusRunning(t *testing.T) {
	r := statusRig(t)
	l := ReadStatus(context.Background(), r.env, "ambit", 8080, 8443)
	if !l.Docker || l.Cluster != "running" || !l.Created || !l.PortsInUse || !l.PortsByAmbit || l.Next != "" {
		t.Fatalf("status = %+v", l)
	}
}

// Docker stopped: no kind or Docker call that would fail, and the one command that fixes it.
func TestReadStatusDockerStopped(t *testing.T) {
	r := statusRig(t)
	r.env.Docker = func() DockerInfo { return DockerInfo{Err: "Cannot connect to the Docker daemon"} }
	r.kind.existsErr = errors.New("must not be called")
	l := ReadStatus(context.Background(), r.env, "ambit", 8080, 8443)
	if l.Docker || l.Cluster != "unknown" || !strings.HasSuffix(l.Next, ", then run ambit local up") || r.kind.existsCalls != 0 {
		t.Fatalf("status = %+v (kind calls %d)", l, r.kind.existsCalls)
	}
	if !strings.Contains(l.DockerError, "Cannot connect") {
		t.Fatalf("the reason is missing: %+v", l)
	}
}

func TestReadStatusNodeStopped(t *testing.T) {
	r := statusRig(t)
	r.env.ContainerRunning = func(string) (bool, error) { return false, nil }
	r.env.PortFree = func(int) bool { return true }
	r.ops.labels = false // the API does not answer; it must not even be asked
	l := ReadStatus(context.Background(), r.env, "ambit", 8080, 8443)
	if l.Cluster != "stopped" || l.Next != "docker start ambit-control-plane" || l.PortsInUse {
		t.Fatalf("status = %+v", l)
	}
	if len(r.contexts) != 0 {
		t.Fatalf("a stopped node was asked for its labels: %v", r.contexts)
	}
}

func TestReadStatusAbsent(t *testing.T) {
	r := statusRig(t)
	r.kind.exists = false
	l := ReadStatus(context.Background(), r.env, "try", 8080, 8443)
	if l.Cluster != "absent" || l.Next != "ambit local up --name try" {
		t.Fatalf("status = %+v", l)
	}
}

func TestReadStatusForeignCluster(t *testing.T) {
	r := statusRig(t)
	r.ops.labels = false // the node has no ownership label
	l := ReadStatus(context.Background(), r.env, "ambit", 8080, 8443)
	if l.Created || l.PortsByAmbit || l.Cluster != "not created by ambit local up" {
		t.Fatalf("status = %+v", l)
	}
}

// Ports in use by something else than the local cluster are not "in use by Ambit".
func TestReadStatusPortsOfAnotherProgram(t *testing.T) {
	r := statusRig(t)
	r.kind.exists = false
	l := ReadStatus(context.Background(), r.env, "ambit", 8080, 8443)
	if !l.PortsInUse || l.PortsByAmbit {
		t.Fatalf("status = %+v", l)
	}
}
