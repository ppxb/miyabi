package main

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestMainPrintsRunError(t *testing.T) {
	// Re-exec the test binary so main runs with its own process and exit code.
	// The test flags in os.Args are unsupported, so run fails before any service starts.
	if os.Getenv("MIYABI_MAIN_TEST") == "1" {
		main()
		return
	}
	command := exec.Command(os.Args[0], "-test.run=TestMainPrintsRunError")
	command.Env = append(os.Environ(), "MIYABI_MAIN_TEST=1")
	output, err := command.CombinedOutput()
	var exitError *exec.ExitError
	if !errors.As(err, &exitError) || exitError.ExitCode() != 1 {
		t.Fatalf("main exit = %v, output = %q", err, output)
	}
	if !strings.Contains(string(output), "usage: miyabi;") {
		t.Fatalf("stderr did not include the run error: %q", output)
	}
}

func TestRunRejectsUnsupportedArgumentsBeforeLoadingConfig(t *testing.T) {
	// Even if argument validation regresses, do not start any application services.
	t.Setenv("MIYABI_LOG_LEVEL", "invalid-test-level")
	for _, args := range [][]string{
		{"-config", "config.toml"}, {"-listen", ":9090"}, {"-data-dir", "./other"},
		{"-log-level", "debug"},
		{"unknown"}, {"healthcheck"}, {"healthcheck", "-listen", ":9090"}, {"healthcheck", "extra"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			if err := run(t.Context(), args); err == nil || !strings.Contains(err.Error(), "usage: miyabi;") ||
				!strings.Contains(err.Error(), "MIYABI_*") {
				t.Fatalf("unsupported arguments did not return configuration guidance: %v", err)
			}
		})
	}
}
