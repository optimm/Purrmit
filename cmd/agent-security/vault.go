package main

import (
	"errors"
	"io"
	"os"

	"agent-security/internal/vault"
)

const vaultUsage = `       purrmit vault add NAME --stdin
       purrmit vault list
       purrmit vault remove NAME --confirm`

type vaultStore interface {
	Add(string, []byte) error
	List() ([]string, error)
	Remove(string) error
}

func runVault(args []string, input *os.File, out io.Writer, store vaultStore) error {
	if len(args) == 0 {
		return errors.New("expected vault add, vault list or vault remove")
	}
	switch args[0] {
	case "help", "-h", "--help":
		if len(args) != 1 {
			return errors.New("expected vault help")
		}
		_, err := io.WriteString(out, "Usage:\n"+vaultUsage+"\n")
		return err
	case "add":
		if len(args) != 3 || !vault.ValidName(args[1]) || args[2] != "--stdin" {
			return errors.New("expected vault add NAME --stdin with a valid vault name")
		}
		return addVaultSecret(args[1], input, store)
	case "list":
		if len(args) != 1 {
			return errors.New("expected vault list")
		}
		names, err := store.List()
		if err != nil {
			return vaultError(err, "could not list vault entries")
		}
		for _, name := range names {
			if !vault.ValidName(name) {
				return errors.New("vault returned an invalid name")
			}
		}
		for _, name := range names {
			if _, err := io.WriteString(out, name+"\n"); err != nil {
				return errors.New("could not write vault names")
			}
		}
		return nil
	case "remove":
		if len(args) != 3 || !vault.ValidName(args[1]) || args[2] != "--confirm" {
			return errors.New("expected vault remove NAME --confirm with a valid vault name")
		}
		if err := store.Remove(args[1]); err != nil {
			return vaultError(err, "could not remove vault entry")
		}
		return nil
	default:
		return errors.New("expected vault add, vault list or vault remove")
	}
}

func addVaultSecret(name string, input *os.File, store vaultStore) error {
	info, err := input.Stat()
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		return errors.New("vault add requires stdin from a pipe")
	}

	// Reserve space for a final CRLF and one byte to detect excess input.
	var buffer [vault.MaxBytes + 3]byte
	defer clear(buffer[:])
	n, err := io.ReadFull(input, buffer[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return errors.New("could not read vault secret from stdin")
	}
	secret := buffer[:n]
	if len(secret) > 0 && secret[len(secret)-1] == '\n' {
		secret = secret[:len(secret)-1]
		if len(secret) > 0 && secret[len(secret)-1] == '\r' {
			secret = secret[:len(secret)-1]
		}
	}
	if len(secret) == 0 || len(secret) > vault.MaxBytes {
		return errors.New("vault secret must contain between 1 and 4096 bytes")
	}
	if err := store.Add(name, secret); err != nil {
		return vaultError(err, "could not add vault entry")
	}
	return nil
}

func vaultError(err error, fallback string) error {
	switch {
	case errors.Is(err, vault.ErrExists):
		return errors.New("vault name already exists")
	case errors.Is(err, vault.ErrNotFound):
		return errors.New("no managed vault entry with that name")
	case errors.Is(err, vault.ErrUnavailable):
		return errors.New("vault requires macOS Keychain and a cgo-enabled build")
	default:
		return errors.New(fallback)
	}
}
