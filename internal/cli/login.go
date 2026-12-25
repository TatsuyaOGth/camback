package cli

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TatsuyaOGth/camback/internal/config"
	"github.com/TatsuyaOGth/camback/internal/credential"
	"github.com/TatsuyaOGth/camback/internal/transport/sftp"
)

// askPasswordFunc is replaced in tests.
var askPasswordFunc = sftp.AskPassword

func (a *app) loginCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "login [remote]",
		Short: "Save the password of a NAS in the OS's credential store",
		Long: `login asks for the password of a remote, logs in with it once, and saves it in
the macOS Keychain, the Windows Credential Manager or the Linux Secret Service.
Later runs use it instead of asking; ssh-agent and key files are still tried
first. "camback logout" removes it.

The remote is its name in the config ([remote.<name>]). It can be left out
when the config has only one SFTP remote.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return a.login(cmd.Context(), args) },
	}
}

func (a *app) logoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout [remote]",
		Short: "Remove the password saved by camback login",
		Long: `logout removes the password that "camback login" saved for a remote.

The remote is its name in the config ([remote.<name>]). It can be left out
when the config has only one SFTP remote.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return a.logout(cmd.Context(), args) },
	}
}

func (a *app) login(ctx context.Context, args []string) error {
	r, err := a.sftpRemote(args)
	if err != nil {
		return err
	}
	pw, err := askPasswordFunc(ctx, r, a.prompt)
	if err != nil {
		return err
	}
	if pw == "" {
		return errors.New("an empty password is not saved")
	}
	if _, err := await(ctx, func() (struct{}, error) { return struct{}{}, credential.Set(r.String(), pw) }); err != nil {
		hint := ""
		if runtime.GOOS == "linux" {
			hint = " (it needs a Secret Service, such as GNOME Keyring or KWallet)"
		}
		return fmt.Errorf("the password is correct but could not be saved: %w%s", err, hint)
	}
	fmt.Fprintf(a.stdout, "Saved the password for %s.\n", r)
	return nil
}

func (a *app) logout(ctx context.Context, args []string) error {
	r, err := a.sftpRemote(args)
	if err != nil {
		return err
	}
	_, err = await(ctx, func() (struct{}, error) { return struct{}{}, credential.Delete(r.String()) })
	switch {
	case errors.Is(err, credential.ErrNotFound):
		fmt.Fprintf(a.stdout, "No password is saved for %s.\n", r)
		return nil
	case err != nil:
		return fmt.Errorf("remove the password for %s: %w", r, err)
	}
	fmt.Fprintf(a.stdout, "Removed the password for %s.\n", r)
	return nil
}

// sftpRemote returns the remote named in args, or the only SFTP remote.
func (a *app) sftpRemote(args []string) (config.Remote, error) {
	cfg, _, err := a.loadConfig(false)
	if err != nil {
		return config.Remote{}, err
	}
	var names []string
	for name, r := range cfg.Remotes {
		if !r.IsLocal() {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(args) == 0 {
		switch len(names) {
		case 0:
			return config.Remote{}, errors.New("the config has no SFTP remote")
		case 1:
			return cfg.Remotes[names[0]], nil
		}
		return config.Remote{}, fmt.Errorf("the config has several SFTP remotes; name one of: %s", strings.Join(names, ", "))
	}
	r, ok := cfg.Remotes[args[0]]
	switch {
	case !ok:
		return config.Remote{}, fmt.Errorf("remote %q is not in the config (SFTP remotes: %s)", args[0], strings.Join(names, ", "))
	case r.IsLocal():
		return config.Remote{}, fmt.Errorf("remote %q is a folder on this PC; camback does not log in to it", args[0])
	}
	return r, nil
}
