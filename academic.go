package main

import (
	"context"
	"errors"
	"flag"
	"fmt"

	"hustorbit-backend/internal/academic"
	"hustorbit-backend/internal/store"
)

func importAcademic(ctx context.Context, databasePath string, args []string) error {
	flags := flag.NewFlagSet("import-academic", flag.ContinueOnError)
	dryRun := flags.Bool("dry-run", false, "validate the bundle without opening the database")
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Usage: hustorbit-backend import-academic [flags] <file>")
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
		return errors.New("one academic bundle file is required")
	}
	bundle, err := academic.ReadBundle(flags.Arg(0))
	if err != nil {
		return fmt.Errorf("read academic bundle: %w", err)
	}
	if *dryRun {
		fmt.Printf("Validated schemaVersion %d: %d curricula and %d academic policies.\n",
			bundle.SchemaVersion, len(bundle.Curricula), len(bundle.Policies))
		return nil
	}
	db, err := store.Open(ctx, databasePath)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.ImportAcademic(ctx, bundle); err != nil {
		return err
	}
	fmt.Printf("Loaded %d curricula and %d academic policies.\n", len(bundle.Curricula), len(bundle.Policies))
	return nil
}
