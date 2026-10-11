package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func main() {
	// Resolve the project root (where main.go / whatsapp.db live) so this tool
	// works from any checkout without hardcoded absolute paths.
	// Override with WB1_ROOT if you run it from outside the repo.
	repoRoot := os.Getenv("WB1_ROOT")
	if repoRoot == "" {
		wd, err := os.Getwd()
		if err != nil {
			fmt.Printf("Failed to determine working directory: %v\n", err)
			os.Exit(1)
		}
		repoRoot = wd
	}

	// Source DB: relative to the repo root by default, overridable via env.
	src := os.Getenv("WB1_SRC_DB")
	if src == "" {
		src = filepath.Join(repoRoot, "whatsapp.db")
	}
	if _, err := os.Stat(src); err != nil {
		fmt.Printf("Source DB not found at %s: %v\n", src, err)
		os.Exit(1)
	}

	// Temp DB copy: use the OS temp dir (honours TMPDIR on every platform).
	tmpDir := filepath.Join(os.TempDir(), "wb1-debug")
	if err := os.MkdirAll(tmpDir, 0755); err != nil {
		fmt.Printf("Failed to create temp dir %s: %v\n", tmpDir, err)
		os.Exit(1)
	}
	tmpDB := filepath.Join(tmpDir, "whatsapp.db")

	fmt.Println("Starting bot with temp DB at:", tmpDB)

	// Copy the DB to a temp location (pure Go — no shell, works on Windows/macOS/Linux).
	data, err := os.ReadFile(src)
	if err != nil {
		fmt.Printf("Failed to read source DB %s: %v\n", src, err)
		os.Exit(1)
	}
	if err := os.WriteFile(tmpDB, data, 0644); err != nil {
		fmt.Printf("Failed to write temp DB %s: %v\n", tmpDB, err)
		os.Exit(1)
	}

	// Point the bot at the temp DB via env var.
	env := os.Environ()
	env = append(env, "DB_PATH="+tmpDB)

	start := time.Now()
	cmd := exec.Command("go", "run", "main.go")
	cmd.Dir = repoRoot
	cmd.Env = env
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		fmt.Printf("Bot exited after %v with error: %v\n", time.Since(start), err)
	} else {
		fmt.Printf("Bot exited after %v (clean exit)\n", time.Since(start))
	}
}
