package main

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

const a088NotifyTimeout = 5 * time.Second

// syncNotify delivers a desktop notification. Overridden in tests.
var syncNotify = desktopNotify

// desktopNotify sends a desktop notification via notify-send on Linux or
// osascript on macOS, with a 5 s timeout and no shell. Other OSes are a no-op.
func desktopNotify(title, body string) error {
	ctx, cancel := context.WithTimeout(context.Background(), a088NotifyTimeout)
	defer cancel()

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "linux":
		cmd = exec.CommandContext(ctx, "notify-send", "--app-name=lw", title, body)
	case "darwin":
		script := fmt.Sprintf(`display notification "%s" with title "%s"`,
			a088EscapeAppleScript(body), a088EscapeAppleScript(title))
		cmd = exec.CommandContext(ctx, "osascript", "-e", script)
	default:
		return nil
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}

func a088EscapeAppleScript(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}

func a088TruncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := 0
	for i := 0; i < len(s); {
		_, size := utf8.DecodeRuneInString(s[i:])
		if i+size > maxBytes {
			break
		}
		i += size
		cut = i
	}
	return s[:cut]
}
