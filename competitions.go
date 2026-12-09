package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"hustorbit-backend/internal/competition"
	"hustorbit-backend/internal/store"
)

func importCompetitions(ctx context.Context, databasePath string, args []string) error {
	flags := flag.NewFlagSet("import-competitions", flag.ContinueOnError)
	dryRun := flags.Bool("dry-run", false, "preview without publishing or running migrations")
	sourceCommit := flags.String("source-commit", "", "full Git commit SHA of the curated data")
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Usage: hustorbit-backend import-competitions [flags] <directory>")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return errors.New("one competition data directory is required")
	}
	if *sourceCommit != "" {
		if _, err := hex.DecodeString(*sourceCommit); err != nil || (len(*sourceCommit) != 40 && len(*sourceCommit) != 64) {
			return errors.New("source-commit must be a full Git commit SHA")
		}
	}
	commit := strings.ToLower(*sourceCommit)
	editions, err := competition.ReadDirectory(flags.Arg(0))
	if err != nil {
		return err
	}

	var changes []store.CompetitionChange
	if *dryRun {
		changes, err = store.PreviewCompetitionImport(ctx, databasePath, editions, commit)
	} else {
		db, openErr := store.Open(ctx, databasePath)
		if openErr != nil {
			return openErr
		}
		defer db.Close()
		changes, err = db.ImportCompetitions(ctx, editions, commit)
	}
	if err != nil {
		return err
	}

	report := struct {
		DryRun  bool                      `json:"dry_run"`
		Changes []store.CompetitionChange `json:"changes"`
	}{DryRun: *dryRun, Changes: changes}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(report)
}
