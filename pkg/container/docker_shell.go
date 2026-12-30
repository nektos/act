//go:build !(WITHOUT_DOCKER || !(linux || darwin || windows || netbsd))

package container

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/moby/moby/client"
	"github.com/nektos/act/pkg/common"
	"golang.org/x/term"
)

var (
	stdinOnce   sync.Once
	stdinChunks chan []byte
)

// stdin is read by one goroutine for the whole process. A read cannot be cancelled, so a reader
// per shell would outlive it and swallow the first key typed into the next one.
func stdin() <-chan []byte {
	stdinOnce.Do(func() {
		stdinChunks = make(chan []byte)
		go func() {
			defer close(stdinChunks)
			for {
				buf := make([]byte, 1024)
				n, err := os.Stdin.Read(buf)
				if n > 0 {
					stdinChunks <- buf[:n]
				}
				if err != nil {
					return
				}
			}
		}()
	})
	return stdinChunks
}

// Shell attaches the terminal to an interactive shell in the running container and returns
// when that shell exits.
func (cr *containerReference) Shell(env map[string]string, workdir string) common.Executor {
	return common.NewPipelineExecutor(
		cr.connect(),
		cr.find(),
		cr.shell(env, workdir),
	).IfNot(common.Dryrun)
}

func (cr *containerReference) shell(env map[string]string, workdir string) common.Executor {
	return func(ctx context.Context) error {
		if cr.id == "" {
			return fmt.Errorf("container %s does not exist", cr.input.Name)
		}
		switch {
		case workdir == "":
			workdir = cr.input.WorkingDir
		case !strings.HasPrefix(workdir, "/"):
			workdir = cr.input.WorkingDir + "/" + workdir
		}
		envList := make([]string, 0, len(env)+1)
		if t := os.Getenv("TERM"); t != "" {
			envList = append(envList, "TERM="+t)
		}
		for k, v := range env {
			envList = append(envList, fmt.Sprintf("%s=%s", k, v))
		}

		idResp, err := cr.cli.ExecCreate(ctx, cr.id, client.ExecCreateOptions{
			Cmd:          []string{"sh", "-c", "command -v bash >/dev/null && exec bash; exec sh"},
			WorkingDir:   workdir,
			Env:          envList,
			TTY:          true,
			AttachStdin:  true,
			AttachStdout: true,
			AttachStderr: true,
		})
		if err != nil {
			return fmt.Errorf("failed to create exec: %w", err)
		}
		resp, err := cr.cli.ExecAttach(ctx, idResp.ID, client.ExecAttachOptions{TTY: true})
		if err != nil {
			return fmt.Errorf("failed to attach to exec: %w", err)
		}
		defer resp.Close()
		// a write to a shell that stopped reading blocks, closing the connection releases it
		defer context.AfterFunc(ctx, resp.Close)()

		if width, height, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
			if _, err := cr.cli.ExecResize(ctx, idResp.ID, client.ExecResizeOptions{Width: uint(width), Height: uint(height)}); err != nil {
				common.Logger(ctx).Debugf("failed to resize the shell: %v", err)
			}
		}

		state, err := term.MakeRaw(int(os.Stdin.Fd()))
		if err != nil {
			return fmt.Errorf("failed to set the terminal to raw mode: %w", err)
		}
		defer func() {
			if err := term.Restore(int(os.Stdin.Fd()), state); err != nil {
				common.Logger(ctx).Warnf("failed to restore the terminal: %v", err)
			}
		}()

		done := make(chan error, 1)
		go func() {
			_, err := io.Copy(os.Stdout, resp.Reader)
			done <- err
		}()

		input := stdin()
		for {
			select {
			case chunk, ok := <-input:
				if !ok {
					input = nil
					if err := resp.CloseWrite(); err != nil {
						common.Logger(ctx).Debugf("failed to close the shell input: %v", err)
					}
					continue
				}
				if _, err := resp.Conn.Write(chunk); err != nil {
					common.Logger(ctx).Debugf("failed to write to the shell: %v", err)
				}
			case err := <-done:
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}
