package local

import (
	"context"

	"github.com/craftsman-apps/ambit/internal/cli/checks"
)

// ReadStatus reads what is true of the local cluster name for `ambit status --local`: Docker, the kind cluster, its
// node container and the two host ports. It changes nothing, opens no port-forward and calls no Docker command
// before `docker info` has answered. Next is the one command that fixes what it found.
func ReadStatus(ctx context.Context, e *Env, name string, httpPort, httpsPort int) checks.SummaryLocal {
	l := checks.SummaryLocal{Name: name, HTTPPort: httpPort, HTTPSPort: httpsPort, Cluster: "unknown"}
	up := "ambit local up" + nameFlag(name)
	d := e.Docker()
	l.Docker = d.Reachable
	if !d.Reachable {
		l.DockerError = d.Err
		l.Next = dockerNext() + ", then run " + up
		return l
	}
	httpBusy, httpsBusy := !e.PortFree(httpPort), !e.PortFree(httpsPort)
	l.PortsInUse = httpBusy || httpsBusy
	exists, err := e.Kind.Exists(name)
	if err != nil {
		l.DockerError = err.Error()
		l.Next = "run docker ps; when it answers, run ambit status --local again"
		return l
	}
	if !exists {
		l.Cluster, l.Next = "absent", up
		return l
	}
	cp, err := e.Kind.ControlPlane(name)
	if err != nil {
		l.DockerError = err.Error()
		return l
	}
	if e.ContainerRunning != nil {
		if running, err := e.ContainerRunning(cp); err == nil && !running {
			l.Cluster, l.Next = "stopped", "docker start "+cp
			return l
		}
	}
	l.Cluster = "running"
	own, err := e.Owner(ctx, name)
	switch {
	case err != nil:
		l.DockerError = err.Error()
	case own.Verdict == Owned:
		l.Created = true
	default:
		l.Cluster = "not created by ambit local up"
	}
	// Both ports must be busy: with one free, the cluster was made with other ports and the busy one is another program's.
	l.PortsByAmbit = httpBusy && httpsBusy && l.Created
	return l
}
