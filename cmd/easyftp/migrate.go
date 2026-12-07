// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/paulmataruso/easyftp/internal/migrations"
	"github.com/paulmataruso/easyftp/internal/platform/config"
	"github.com/paulmataruso/easyftp/internal/platform/db"
)

func newMigrate() *cobra.Command {
	var wait time.Duration
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "Manage the database schema (connects as easyftp_owner)",
	}
	cmd.PersistentFlags().DurationVar(&wait, "wait", 30*time.Second, "how long to wait for the database to accept connections")

	// open connects as the owner role; only the DB settings are validated.
	open := func(ctx context.Context) (*migrations.Runner, func(), error) {
		cfg, err := config.LoadEnv()
		if err != nil {
			return nil, nil, err
		}
		conn, err := db.OpenSQL(cfg, db.RoleOwner)
		if err != nil {
			return nil, nil, err
		}
		if err := waitForDB(ctx, conn, wait); err != nil {
			conn.Close()
			return nil, nil, err
		}
		r, err := migrations.New(conn)
		if err != nil {
			conn.Close()
			return nil, nil, err
		}
		return r, func() { conn.Close() }, nil
	}

	cmd.AddCommand(
		&cobra.Command{Use: "up", Short: "Apply all pending migrations", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				r, closeFn, err := open(cmd.Context())
				if err != nil {
					return err
				}
				defer closeFn()
				n, err := r.Up(cmd.Context())
				if err != nil {
					return err
				}
				v, _ := r.Version(cmd.Context())
				fmt.Fprintf(cmd.OutOrStdout(), "applied %d migration(s); schema version %d\n", n, v)
				return nil
			}},
		downCmd(open),
		&cobra.Command{Use: "status", Short: "List migrations and whether they are applied", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				r, closeFn, err := open(cmd.Context())
				if err != nil {
					return err
				}
				defer closeFn()
				rows, err := r.Status(cmd.Context())
				if err != nil {
					return err
				}
				for _, s := range rows {
					state := "pending"
					if s.Applied {
						state = "applied"
					}
					fmt.Fprintf(cmd.OutOrStdout(), "%-8s %05d  %s\n", state, s.Version, s.Name)
				}
				return nil
			}},
		&cobra.Command{Use: "version", Short: "Print the applied schema version", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				r, closeFn, err := open(cmd.Context())
				if err != nil {
					return err
				}
				defer closeFn()
				v, err := r.Version(cmd.Context())
				if err != nil {
					return err
				}
				latest, _ := migrations.Latest()
				fmt.Fprintf(cmd.OutOrStdout(), "applied %d, binary expects %d\n", v, latest)
				return nil
			}},
	)
	return cmd
}

func downCmd(open func(context.Context) (*migrations.Runner, func(), error)) *cobra.Command {
	var all bool
	c := &cobra.Command{Use: "down", Short: "Roll back the latest migration (--all for every migration)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, closeFn, err := open(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			n, err := r.Down(cmd.Context(), all)
			if err != nil {
				return err
			}
			v, _ := r.Version(cmd.Context())
			fmt.Fprintf(cmd.OutOrStdout(), "rolled back %d migration(s); schema version %d\n", n, v)
			return nil
		}}
	c.Flags().BoolVar(&all, "all", false, "roll back every migration")
	return c
}

func waitForDB(ctx context.Context, conn *sql.DB, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := conn.PingContext(pctx)
		cancel()
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return fmt.Errorf("database not reachable: %w", err)
		}
		time.Sleep(time.Second)
	}
}
