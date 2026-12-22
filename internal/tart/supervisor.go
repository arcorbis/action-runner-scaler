package tart

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// SupervisorCommand is the internal entrypoint of the detached Tart runner process.
const SupervisorCommand = "_tart-supervisor"

const (
	supervisorStarted       = 'S'
	supervisorOnline        = 'O'
	supervisorRunnerFailed  = 1
	supervisorRemovalFailed = 2
)

type supervision struct {
	Config  Config
	Name    string
	Address netip.Addr
	JIT     string
}

// Supervise starts the detached runner supervisor.
func (system System) Supervise(r *Runtime, address netip.Addr, request runner.Request) (<-chan struct{}, error) {
	binary, err := os.Executable()
	if err != nil {
		return nil, err
	}
	config := r.config
	config.Commands = nil
	input, err := json.Marshal(supervision{Config: config, Name: request.Name, Address: address, JIT: request.JITConfig})
	if err != nil {
		return nil, errors.New("encode Tart supervision request")
	}
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer write.Close()
	command := exec.Command(binary, SupervisorCommand)
	command.Env = system.Environment
	command.Stdin = bytes.NewReader(input)
	command.Stderr = os.Stderr
	command.ExtraFiles = []*os.File{write}
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := command.Start(); err != nil {
		read.Close()
		return nil, err
	}
	_ = write.Close()
	if err := awaitSupervisor(read); err != nil {
		read.Close()
		// The supervisor leads its process group: the kill also reaches the programs that it started.
		_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		_ = command.Wait()
		return nil, err
	}
	exited := make(chan struct{})
	go func() {
		defer logging.Recover(r.logger())
		defer close(exited)
		defer read.Close()
		var message [1]byte
		if _, err := io.ReadFull(read, message[:]); err == nil && message[0] == supervisorOnline && request.Online != nil {
			request.Online()
		}
		_ = command.Wait()
		status := command.ProcessState.ExitCode()
		if status < 0 || status&supervisorRunnerFailed != 0 {
			r.metrics().NonZeroExit(request.Class.Name)
		}
		if status >= 0 && status&supervisorRemovalFailed != 0 {
			r.metrics().TartError(fmt.Errorf("remove Tart VM: %w", errors.New("supervisor removal failed")))
		}
	}()
	return exited, nil
}

func awaitSupervisor(read *os.File) error {
	if err := read.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	var message [1]byte
	if _, err := io.ReadFull(read, message[:]); err != nil || message[0] != supervisorStarted {
		return errors.New("Tart supervisor did not start the runner")
	}
	return read.SetReadDeadline(time.Time{})
}

// ReadyPipe returns the pipe on which the supervisor reports to its parent: file descriptor 3. It is closed on exec,
// so that the programs that the supervisor starts do not hold it open.
func ReadyPipe() *os.File {
	syscall.CloseOnExec(3)
	return os.NewFile(3, "ready")
}

// Supervise holds the SSH process and removes its VM after the runner exits.
// Reports on ready contain fixed bytes. They can be lost when the scaler restarts.
func Supervise(input io.Reader, ready io.Writer, logger *slog.Logger) int {
	var request supervision
	if err := json.NewDecoder(input).Decode(&request); err != nil {
		return supervisorRunnerFailed
	}
	request.Config.Commands = System{Environment: []string{"HOME=" + os.Getenv("HOME")}}
	runtime, err := New(request.Config)
	if err != nil || !runtime.managedName(request.Name) || !request.Address.IsValid() || request.JIT == "" {
		return supervisorRunnerFailed
	}
	runtime.Logger = logger
	defer logging.Recover(logger)

	started := make(chan struct{})
	session, err := runtime.StartRunnerSession(request.Address, runner.Request{
		Name: request.Name, Class: runner.MacOS(), JITConfig: request.JIT,
		Online: func() {
			<-started
			_, _ = ready.Write([]byte{supervisorOnline})
		},
	})
	if err != nil {
		return supervisorRunnerFailed
	}
	_, _ = ready.Write([]byte{supervisorStarted})
	close(started)
	return <-session
}
