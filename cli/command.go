package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"

	log "github.com/sirupsen/logrus"
)

var runner commandRunner = &defaultCommandRunner{}

// Settings is global cli settings
var Settings = struct {
	// Verbose toggles verbose output for commands.
	Verbose bool
}{}

// Command creates a new command.
func Command(command string, args ...string) *exec.Cmd { return runner.Command(command, args...) }

// CommandInteractive creates a new interactive command.
func CommandInteractive(command string, args ...string) *exec.Cmd {
	return runner.CommandInteractive(command, args...)
}

type commandRunner interface {
	Command(command string, args ...string) *exec.Cmd
	CommandInteractive(command string, args ...string) *exec.Cmd
}

var _ commandRunner = (*defaultCommandRunner)(nil)

type defaultCommandRunner struct{}

func (d defaultCommandRunner) Command(command string, args ...string) *exec.Cmd {
	cmd := exec.Command(command, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	log.Trace("cmd ", quotedArgs(cmd.Args))

	return cmd
}

func (d defaultCommandRunner) CommandInteractive(command string, args ...string) *exec.Cmd {
	cmd := exec.Command(command, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	log.Trace("cmd int ", quotedArgs(cmd.Args))

	return cmd
}

func quotedArgs(args []string) string {
	var q []string
	for _, s := range args {
		q = append(q, strconv.Quote(s))
	}
	return fmt.Sprintf("%v", q)
}

// stdin is the input Prompt reads answers from. It is a variable so tests
// can substitute a fixed reader.
var stdin io.Reader = os.Stdin

// Prompt prompts for input with a question. It returns true only if answer is y or Y.
// A missing answer (EOF, bare Enter) is treated as "no", which is the safe
// default for the destructive actions Prompt usually guards. Callers for
// which "no" is itself destructive must use PromptWithError instead, so a
// non-interactive run cannot silently take the destructive branch.
func Prompt(question string) bool {
	yes, _ := PromptWithError(question)
	return yes
}

// PromptWithError is like Prompt, but reports an error when no answer could
// be read at all (EOF on a closed or piped stdin). An explicit answer,
// including a bare Enter selecting the default "no", returns a nil error.
func PromptWithError(question string) (bool, error) {
	fmt.Print(question)
	fmt.Print("? [y/N] ")
	fmt.Print("\033[0m") // reset all formatting modes (if any) used by the question string

	var answer string
	_, err := fmt.Fscanln(stdin, &answer)
	if err != nil && answer == "" {
		if errors.Is(err, io.EOF) {
			return false, err
		}
		// bare Enter: the user explicitly selected the default "no".
		return false, nil
	}

	return answer != "" && (answer[0] == 'Y' || answer[0] == 'y'), nil
}
