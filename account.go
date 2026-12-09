package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"hustorbit-backend/internal/store"
)

func createUser(ctx context.Context, database *store.Store, username string) error {
	password, err := readPassword()
	if err != nil {
		return fmt.Errorf("read password: %w", err)
	}
	if _, err := database.CreateUser(ctx, username, password); err != nil {
		return fmt.Errorf("create user: %w", err)
	}
	fmt.Println("User created.")
	return nil
}

func readPassword() (string, error) {
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		fmt.Fprint(os.Stderr, "Password: ")
		password, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return string(password), err
	}

	// Allow local provisioning scripts to pass one password via stdin.
	line, err := bufio.NewReader(io.LimitReader(os.Stdin, 75)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), nil
}
