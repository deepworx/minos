package cli

import (
	"bufio"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

// writeConfirmHelp explains confirmWrite in a command's help.
const writeConfirmHelp = "Writing anywhere but below the gitignored\n" +
	"<root>/" + DefaultRenderDir + " asks for confirmation unless --yes is given."

// addWriteYesFlag registers --yes for a command that writes files.
func addWriteYesFlag(cmd *cobra.Command, yes *bool) {
	cmd.Flags().BoolVarP(yes, "yes", "y", false, "write outside <root>/"+DefaultRenderDir+" without asking")
}

// confirmWrite asks the operator before files that may hold secrets are
// written to target, unless target is inside the gitignored
// <root>/rendered or yes is set. what names the files, e.g. "2 configs".
func confirmWrite(cmd *cobra.Command, root, target, what string, yes bool) error {
	if yes {
		return nil
	}
	renderDir := filepath.Join(root, DefaultRenderDir)
	inside, err := isWithin(renderDir, target)
	if err != nil {
		return err
	}
	if inside {
		return nil
	}
	if !confirm(cmd, fmt.Sprintf("Write %s to %s, outside the gitignored %s?", what, target, renderDir)) {
		return errors.New("aborted: nothing written")
	}

	return nil
}

// isWithin reports whether path is dir or below it.
func isWithin(dir, path string) (bool, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return false, err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false, err
	}
	rel, err := filepath.Rel(absDir, absPath)
	if err != nil {
		return false, nil
	}

	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)), nil
}

func confirm(cmd *cobra.Command, question string) bool {
	fmt.Fprintf(cmd.ErrOrStderr(), "%s [y/N] ", question)
	answer, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	if err != nil && answer == "" {
		fmt.Fprintln(cmd.ErrOrStderr())

		return false
	}
	answer = strings.ToLower(strings.TrimSpace(answer))

	return answer == "y" || answer == "yes"
}
