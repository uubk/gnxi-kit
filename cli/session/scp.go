package session

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// Replies of an SCP sink (the rcp protocol): one byte, and after a warning
// or an error a line of text.
const (
	scpOK      = 0
	scpWarning = 1
	scpFatal   = 2
	// scpSink is the command that makes the host take a file: what "scp
	// file user@host:path" of OpenSSH asks for (with -O since 9.0).
	scpSink = "scp -t "
	// scpMode is the mode of the file told to the host.
	scpMode  = "C0644"
	scpChunk = 32 * 1024
	// scpExitWait is how long the host may take to end the command once it
	// has acknowledged the file.
	scpExitWait = 10 * time.Second
)

// ErrSCP reports that the host refused a file.
var ErrSCP = errors.New("the host refused the file")

// Upload is a file to copy to a host with SCP.
type Upload struct {
	// Remote is where the host puts the file, as the path after the colon
	// of "scp file user@host:path": "flash:secondary" (FastIron security
	// guide p.101).
	Remote string
	// Name is the name of the file told to the host, and Size its length.
	Name string
	Size int64
	Data io.Reader
	// Progress, when set, is told how many bytes were written so far.
	Progress func(sent int64)
}

// SCP copies u to target over an SSH connection of its own, as the source
// of "scp". It returns once the host has acknowledged the file; ctx bounds
// all of it.
func SCP(ctx context.Context, target SSH, u Upload) error {
	switch {
	case u.Size <= 0:
		return errors.New("scp: an empty file")
	case u.Name == "" || strings.ContainsAny(u.Name, "\n/") || strings.ContainsAny(u.Remote, "\n '\""):
		return fmt.Errorf("scp: the names %q and %q do not go on a line", u.Name, u.Remote)
	}
	client, err := dial(ctx, target)
	if err != nil {
		return err
	}
	defer client.Close()
	stop := context.AfterFunc(ctx, func() { client.Close() })
	defer stop()
	err = scpSend(client, u)
	if ctx.Err() != nil {
		err = errors.Join(ctx.Err(), err)
	}
	if err != nil {
		return fmt.Errorf("scp to %s:%s: %w", target.Addr, u.Remote, err)
	}
	return nil
}

func scpSend(client *ssh.Client, u Upload) error {
	sess, err := client.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	stdin, err := sess.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return err
	}
	if err := sess.Start(scpSink + u.Remote); err != nil {
		return err
	}
	replies := bufio.NewReader(stdout)
	if err := scpReply(replies); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(stdin, "%s %d %s\n", scpMode, u.Size, u.Name); err != nil {
		return err
	}
	if err := scpReply(replies); err != nil {
		return err
	}
	var sent int64
	buf := make([]byte, scpChunk)
	data := io.LimitReader(u.Data, u.Size)
	for {
		n, rerr := data.Read(buf)
		if n > 0 {
			if _, err := stdin.Write(buf[:n]); err != nil {
				return fmt.Errorf("after %d of %d bytes: %w", sent, u.Size, err)
			}
			sent += int64(n)
			if u.Progress != nil {
				u.Progress(sent)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if sent != u.Size {
		return fmt.Errorf("the file ended after %d of %d bytes", sent, u.Size)
	}
	if _, err := stdin.Write([]byte{scpOK}); err != nil {
		return fmt.Errorf("after the last byte: %w", err)
	}
	if err := scpReply(replies); err != nil {
		return err
	}
	if err := stdin.Close(); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	// The host has the file. One that does not end the command, as a switch
	// that writes its flash may not, is left after scpExitWait; closing the
	// session ends the wait.
	ended := make(chan error, 1)
	go func() { ended <- sess.Wait() }()
	select {
	case err := <-ended:
		// A host that ends the channel without an exit status has still
		// acknowledged the file.
		var missing *ssh.ExitMissingError
		if err != nil && !errors.As(err, &missing) {
			return fmt.Errorf("after the file was acknowledged: %w", err)
		}
	case <-time.After(scpExitWait):
	}
	return nil
}

// scpReply reads one reply of the sink.
func scpReply(r *bufio.Reader) error {
	code, err := r.ReadByte()
	if err != nil {
		return fmt.Errorf("the host ended the copy: %w", err)
	}
	if code == scpOK {
		return nil
	}
	text, _ := r.ReadString('\n')
	text = strings.TrimSpace(text)
	if code != scpWarning && code != scpFatal {
		// A host that prints text where the protocol has a reply.
		return fmt.Errorf("%w: %q", ErrSCP, string(code)+text)
	}
	return fmt.Errorf("%w: %s", ErrSCP, text)
}
