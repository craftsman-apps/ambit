package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/client-go/kubernetes"

	"github.com/craftsman-apps/ambit/internal/adminpw"
	"github.com/craftsman-apps/ambit/internal/cli/kube"
	"github.com/craftsman-apps/ambit/internal/cli/out"
)

func (a *app) adminCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "admin", Short: "Manage the bootstrap admin of an Ambit install"}
	cmd.AddCommand(&cobra.Command{
		Use:   "reset-password",
		Short: "Set a new password for the bootstrap admin and print it once",
		Long: `Ambit keeps only a salted bcrypt hash of the bootstrap admin's password (the Secret ambit-initial-admin, key hash),
so it cannot show the old password. This command makes a new random password, writes its hash, waits until the
console has applied it, and prints the password on the last line of the output, so that PW=$(ambit admin reset-password --yes | tail -n 1) works.
The old password stops working. Use it when the person who installed lost the password, and after an install with helm
alone (without ambit install), where nobody has a password yet.`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error { return a.resetPassword(cmd.Context()) }),
	})
	return cmd
}

func (a *app) resetPassword(ctx context.Context) error {
	p := a.printer()
	c, h, err := a.target("")
	if err != nil {
		return err
	}
	ns := a.g.namespace
	if all, err := h.Values(defaultNames.app, true); err == nil {
		if boot, ok := lookup(all, "bootstrapAdmin.enabled").(bool); ok && !boot {
			return &out.Error{What: "the bootstrap admin is turned off", Why: "bootstrapAdmin.enabled is false: the console removes the account and its password",
				Next: "sign in with your company sign-in, or set bootstrapAdmin.enabled=true and upgrade"}
		}
	}
	line := fmt.Sprintf("Setting a new password for %s in context %s (%s), namespace %s. The old password stops working.", adminpw.Email, c.Context, c.Server, ns)
	if err := kube.Confirm(p, a.stdin(), a.stdinTTY(), a.g.yes, []string{line}, "Set a new password?"); err != nil {
		return err
	}
	pw, err := a.setAdminPassword(ctx, c.Kube, ns)
	if err != nil {
		why := err.Error() + " (run the command again for another password)"
		if pw != "" {
			// The hash is stored: the console will apply it, and the old password stops working then. So the new one is shown.
			p.Line("%s", pw)
			why = err.Error() + ". The password above is stored and works as soon as the console applies it."
		}
		return &out.Error{What: "the new password is not active yet", Why: why,
			Next: "check that the console runs: kubectl -n " + ns + " get pods"}
	}
	p.Line("%s", pw) // the one command whose purpose is to print it; it is not registered with the redactor
	return nil
}

// setAdminPassword makes a new password, writes only its hash, and waits until the console has put it into Dex. When the
// hash is stored but the wait fails, the password is returned with the error: the console may apply the hash later, and
// then nobody else knows the password. It is empty when nothing was stored, or when another reset replaced the hash.
func (a *app) setAdminPassword(ctx context.Context, kc kubernetes.Interface, ns string) (string, error) {
	pw := adminpw.New()
	hash, err := adminpw.Hash(pw)
	if err != nil {
		return "", err
	}
	if err := adminpw.Store(ctx, kc, ns, hash); err != nil {
		return "", err
	}
	if a.testAdminSynced != nil {
		err = a.testAdminSynced(hash)
	} else {
		err = adminpw.WaitSynced(ctx, kc, ns, hash, 2*time.Minute, time.Second)
	}
	if errors.Is(err, adminpw.ErrReplaced) {
		return "", err
	}
	return pw, err
}
