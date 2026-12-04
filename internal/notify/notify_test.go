package notify

import (
	"errors"
	"testing"
)

func TestCommand(t *testing.T) {
	// Quotes and backslashes must reach the program untouched as arguments.
	title, body := `pr-scout: "api"`, `3 high \ push blocked`
	name, args, err := command("darwin", title, body)
	if err != nil || name != "osascript" || args[len(args)-2] != title || args[len(args)-1] != body {
		t.Errorf("darwin: %s %q %v", name, args, err)
	}
	name, args, err = command("linux", title, body)
	if err != nil || name != "notify-send" || args[len(args)-1] != body {
		t.Errorf("linux: %s %q %v", name, args, err)
	}
	if _, _, err := command("plan9", title, body); !errors.Is(err, ErrUnsupported) {
		t.Errorf("plan9: want ErrUnsupported, got %v", err)
	}
}
