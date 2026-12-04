// Package notify shows desktop notifications, so a long review can finish
// while you're in another window.
package notify

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"time"
)

// ErrUnsupported means this platform has no notification command.
var ErrUnsupported = errors.New("desktop notifications are not supported on this platform")

// Send shows a notification. It gives up after a few seconds so a stuck
// notification daemon never holds up a push.
func Send(title, body string) error {
	name, args, err := command(runtime.GOOS, title, body)
	if err != nil {
		return err
	}
	if _, err := exec.LookPath(name); err != nil {
		return ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).Run()
}

// command returns the program and arguments for goos. Text goes in as
// separate arguments, never spliced into a script, so it needs no escaping.
func command(goos, title, body string) (string, []string, error) {
	switch goos {
	case "darwin":
		return "osascript", []string{
			"-e", "on run argv",
			"-e", "display notification (item 2 of argv) with title (item 1 of argv)",
			"-e", "end run",
			title, body,
		}, nil
	case "linux", "freebsd", "openbsd", "netbsd":
		return "notify-send", []string{"--app-name=pr-scout", title, body}, nil
	default:
		return "", nil, ErrUnsupported
	}
}
