package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/craftsman-apps/ambit/internal/adminpw"
	"github.com/craftsman-apps/ambit/internal/cli/kube"
	"github.com/craftsman-apps/ambit/internal/cli/out"
)

// Down runs `ambit local down` (spec 4.2): it deletes the kind cluster only with both ownership proofs.
func Down(ctx context.Context, p *out.Printer, e *Env, name string, in io.Reader, interactive, yes bool) error {
	unlock, err := e.Store.Lock(name)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := e.ReadyDocker(); err != nil {
		return err
	}
	own, err := e.Owner(ctx, name)
	if err != nil {
		return err
	}
	switch own.Verdict {
	case Absent:
		if err := e.Store.Remove(name); err != nil {
			return err
		}
		p.Line("%s no kind cluster named %q; nothing to delete", p.Mark("ok"), name)
		return nil
	case NotOwned:
		return own.Refusal(name)
	}
	if err := kube.Confirm(p, in, interactive, yes, []string{
		fmt.Sprintf("kind cluster: %s (kubectl context %s)", name, KubeContext(name)),
	}, fmt.Sprintf("Delete the kind cluster %q and everything in it?", name)); err != nil {
		return err
	}
	start := time.Now()
	if err := e.Kind.Delete(name, e.Kubeconfig); err != nil {
		// `docker rm -f` of a node can exit 1 when the container is already gone (a race with Docker or with another process).
		// A cluster that no longer exists is the wanted result. Only this error is taken so: another one (for example a
		// kubeconfig context that could not be removed) must still be shown.
		if gone, xerr := e.Kind.Exists(name); !strings.Contains(err.Error(), "docker rm") || xerr != nil || gone {
			p.Step(false, "Deleted kind cluster "+name, time.Since(start))
			return err
		}
	}
	if err := e.Store.Remove(name); err != nil {
		return err
	}
	p.Step(true, "Deleted kind cluster "+name, time.Since(start))
	return nil
}

// Password sets a new bootstrap admin password for the local cluster and prints it (spec 4.2). The cluster keeps only a
// hash of the password, so the old one cannot be printed again; the old one stops working.
func Password(ctx context.Context, p *out.Printer, e *Env, name string) error {
	unlock, err := e.Store.Lock(name) // not while local up or down changes the same cluster
	if err != nil {
		var oe *out.Error
		if !errors.As(err, &oe) {
			err = &out.Error{What: "cannot take the lock of " + name, Why: err.Error(), Next: "check that " + e.Store.Dir + " is writable, then run the command again"}
		}
		return err
	}
	defer unlock()
	if _, err := e.ReadyDocker(); err != nil {
		return err
	}
	own, err := e.Owner(ctx, name)
	if err != nil {
		return err
	}
	switch own.Verdict {
	case Absent:
		return &out.Error{What: fmt.Sprintf("no kind cluster named %q", name), Why: "there is nothing to change", Next: "ambit local up" + nameFlag(name)}
	case NotOwned:
		return own.Refusal(name)
	}
	ops, err := e.OpenOps(e.Kubeconfig, KubeContext(name))
	if err != nil {
		return err
	}
	pw := e.newPassword()
	hash, err := adminpw.Hash(pw)
	if err != nil {
		return err
	}
	if err := ops.SetAdminPassword(ctx, hash); err != nil {
		return &out.Error{What: "the new bootstrap admin password cannot be set", Why: err.Error(),
			Next: "the Secret ambit-initial-admin exists only while bootstrapAdmin.enabled is true; check that the console runs: kubectl --context " + KubeContext(name) + " -n " + Namespace + " get pods"}
	}
	p.Line("%s", pw) // the one command whose purpose is to print it; it is not registered with the redactor
	return nil
}
