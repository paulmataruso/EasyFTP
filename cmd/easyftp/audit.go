// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/spf13/cobra"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/auditcfg"
	"github.com/paulmataruso/easyftp/internal/audit/auditdb"
	"github.com/paulmataruso/easyftp/internal/audit/verifier"
	"github.com/paulmataruso/easyftp/internal/platform/config"
	"github.com/paulmataruso/easyftp/internal/platform/db"
	"github.com/paulmataruso/easyftp/internal/worker"
)

func newAudit() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "audit",
		Short: "Verify, export and checkpoint the audit log",
	}
	cmd.AddCommand(newAuditVerify(), newAuditExport(), newAuditCheckpoint(), newAuditKey())
	return cmd
}

// auditEnv is what the audit commands need: config, a worker-role pool and the signing key.
type auditEnv struct {
	cfg      *config.Config
	pool     *pgxpool.Pool
	key      ed25519.PrivateKey
	settings auditcfg.Settings
}

func openAudit(ctx context.Context) (*auditEnv, func(), error) {
	cfg, err := config.LoadEnv()
	if err != nil {
		return nil, nil, err
	}
	key, err := auditdb.LoadKey(cfg)
	if err != nil {
		return nil, nil, err
	}
	pool, err := db.NewPool(ctx, cfg, db.RoleWorker)
	if err != nil {
		return nil, nil, err
	}
	s, err := auditcfg.Load(ctx, pool, os.Getenv)
	if err != nil {
		pool.Close()
		return nil, nil, &config.Error{Msg: err.Error()}
	}
	return &auditEnv{cfg: cfg, pool: pool, key: key, settings: s}, pool.Close, nil
}

func newAuditVerify() *cobra.Command {
	var from, to int64
	var asJSON, noArchives, deep, record bool
	var bundle, pubFile string
	c := &cobra.Command{
		Use:   "verify",
		Short: "Verify the audit chain, checkpoints and archives (exit 1 on any failure)",
		Long: `Verifies content hashes, the hash chain, signed checkpoints, anchored
checkpoints (file sink) and archive files. With --bundle FILE an exported bundle
is verified offline (--pubkey PEM, default: derived from the local signing key).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			var rep *audit.Report
			if bundle != "" {
				pub, err := offlineKey(pubFile)
				if err != nil {
					return err
				}
				f, err := os.Open(bundle)
				if err != nil {
					return err
				}
				defer f.Close()
				r, hdr, err := audit.VerifyBundle(f, pub, audit.BundleVerifyOptions{})
				if err != nil {
					return fmt.Errorf("verify bundle: %w", err)
				}
				rep = r
				if !asJSON && hdr != nil {
					fmt.Fprintf(cmd.OutOrStdout(), "bundle: seq %d.., installation %s, key %s\n", hdr.FirstSeq, hdr.InstallationID, hdr.KeyFingerprint)
				}
			} else {
				env, closeFn, err := openAudit(ctx)
				if err != nil {
					return err
				}
				defer closeFn()
				v := &verifier.Verifier{DB: env.pool, Pub: env.key.Public().(ed25519.PublicKey), AnchorFile: env.settings.AnchorFile}
				res, err := v.Run(ctx, verifier.Options{From: from, To: to, Archives: !noArchives, DeepArchives: deep, Record: record, Trigger: "cli"})
				if err != nil {
					return fmt.Errorf("verification could not complete: %w", err)
				}
				rep = res.Report
			}
			printReport(cmd.OutOrStdout(), rep, asJSON)
			if !rep.OK {
				return &exitError{code: 1, err: fmt.Errorf("audit verification FAILED (first bad seq %d)", rep.FirstBadSeq)}
			}
			return nil
		},
	}
	c.Flags().Int64Var(&from, "from", 0, "first sequence number to verify (default: start of the live chain)")
	c.Flags().Int64Var(&to, "to", 0, "last sequence number to verify (default: end)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the report as JSON")
	c.Flags().BoolVar(&noArchives, "no-archives", false, "skip the archive file checks")
	c.Flags().BoolVar(&deep, "deep", false, "also verify every archive bundle offline")
	c.Flags().BoolVar(&record, "record", true, "record the run in audit.verification_runs")
	c.Flags().StringVar(&bundle, "bundle", "", "verify an exported bundle file offline instead of the database")
	c.Flags().StringVar(&pubFile, "pubkey", "", "PEM public key for --bundle (default: from the local signing key)")
	return c
}

func offlineKey(pubFile string) (ed25519.PublicKey, error) {
	if pubFile != "" {
		b, err := os.ReadFile(pubFile)
		if err != nil {
			return nil, err
		}
		return audit.LoadPublicKeyPEM(b)
	}
	cfg, err := config.LoadEnv()
	if err != nil {
		return nil, err
	}
	key, err := auditdb.LoadKey(cfg)
	if err != nil {
		return nil, fmt.Errorf("no --pubkey given and no local signing key: %w", err)
	}
	return key.Public().(ed25519.PublicKey), nil
}

func printReport(w io.Writer, r *audit.Report, asJSON bool) {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(r)
		return
	}
	status := "OK"
	if !r.OK {
		status = "FAILED"
	}
	fmt.Fprintf(w, "audit verification: %s\n", status)
	fmt.Fprintf(w, "  events checked:      %d\n", r.EventsChecked)
	fmt.Fprintf(w, "  last verified seq:   %d\n", r.LastVerifiedSeq)
	fmt.Fprintf(w, "  checkpoints:         %d verified, %d unverified of %d\n", r.CheckpointsVerified, r.CheckpointsUnverified, r.CheckpointsTotal)
	if r.KeyFingerprint != "" {
		fmt.Fprintf(w, "  signing key:         %s\n", r.KeyFingerprint)
	}
	for _, f := range r.Failures {
		fmt.Fprintf(w, "  FAIL [%s] seq %d: %s\n", f.Kind, f.Seq, f.Detail)
	}
}

func newAuditExport() *cobra.Command {
	var from, to int64
	var out string
	c := &cobra.Command{
		Use:   "export --from SEQ --to SEQ --out FILE",
		Short: "Export a verifiable bundle of a chain segment and verify it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if out == "" {
				return errors.New("--out is required")
			}
			env, closeFn, err := openAudit(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			n, err := exportSegment(cmd.Context(), env, from, to, out)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "exported %d events to %s (verified)\n", n, out)
			return nil
		},
	}
	c.Flags().Int64Var(&from, "from", 1, "first sequence number")
	c.Flags().Int64Var(&to, "to", 0, "last sequence number (default: chain head)")
	c.Flags().StringVar(&out, "out", "", "output file (JSONL bundle)")
	return c
}

func exportSegment(ctx context.Context, env *auditEnv, from, to int64, out string) (int64, error) {
	head, err := auditdb.GetHead(ctx, env.pool)
	if err != nil {
		return 0, err
	}
	if from < 1 {
		from = 1
	}
	if to == 0 || to > head.Seq {
		to = head.Seq
	}
	if to < from {
		return 0, fmt.Errorf("nothing to export (from %d, chain head %d)", from, head.Seq)
	}
	prev, err := auditdb.ChainHashAt(ctx, env.pool, from-1)
	if err != nil {
		return 0, err
	}
	cps, err := auditdb.LoadCheckpoints(ctx, env.pool, from-1)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o750); err != nil {
		return 0, err
	}
	tmp := out + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	pub := env.key.Public().(ed25519.PublicKey)
	ew, err := audit.NewExportWriter(f, audit.BundleHeader{InstallationID: head.InstallationID, Genesis: head.Genesis().String(),
		FirstSeq: from, FirstPrevHash: prev.String(), KeyFingerprint: audit.Fingerprint(pub)})
	if err != nil {
		f.Close()
		os.Remove(tmp)
		return 0, err
	}
	fail := func(err error) (int64, error) { f.Close(); os.Remove(tmp); return 0, err }
	for _, c := range cps {
		if c.ChainSeq <= to {
			if err := ew.WriteCheckpoint(c); err != nil {
				return fail(err)
			}
		}
	}
	var n int64
	for e, serr := range auditdb.StreamEvents(ctx, env.pool, from-1, to) {
		if serr != nil {
			return fail(serr)
		}
		if err := ew.WriteEvent(e); err != nil {
			return fail(fmt.Errorf("%w (is the range already archived and dropped?)", err))
		}
		n++
	}
	if n == 0 {
		return fail(errors.New("no events in range (already archived? see the archive directory)"))
	}
	if err := ew.Close(); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	f.Close()
	vf, err := os.Open(tmp)
	if err != nil {
		os.Remove(tmp)
		return 0, err
	}
	g := head.Genesis()
	rep, _, verr := audit.VerifyBundle(vf, pub, audit.BundleVerifyOptions{ExpectedGenesis: &g})
	vf.Close()
	if verr != nil || !rep.OK {
		os.Remove(tmp)
		if verr == nil {
			verr = fmt.Errorf("%s at seq %d", rep.Failures[0].Kind, rep.Failures[0].Seq)
		}
		return 0, fmt.Errorf("exported bundle failed verification: %w", verr)
	}
	if err := os.Rename(tmp, out); err != nil {
		return 0, err
	}
	return n, nil
}

func newAuditCheckpoint() *cobra.Command {
	c := &cobra.Command{Use: "checkpoint", Short: "Checkpoint operations"}
	c.AddCommand(&cobra.Command{
		Use:   "now",
		Short: "Seal pending events, sign a checkpoint and send it to the anchor sinks",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			env, closeFn, err := openAudit(ctx)
			if err != nil {
				return err
			}
			defer closeFn()
			a, err := worker.NewAudit(ctx, env.pool, env.key, env.settings, nil, nil)
			if err != nil {
				return err
			}
			if _, err := a.Sealer.SealPending(ctx); err != nil {
				return err
			}
			cp, err := a.Sealer.Checkpoint(ctx, true)
			if err != nil {
				return err
			}
			if cp == nil {
				fmt.Fprintln(cmd.OutOrStdout(), "no new events since the last checkpoint")
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "checkpoint at seq %d, hash %s, key %s\n", cp.ChainSeq, cp.ChainHash, cp.KeyID)
			}
			n, aerr := a.Sealer.AnchorPending(ctx, 1000)
			fmt.Fprintf(cmd.OutOrStdout(), "anchored %d checkpoint(s)\n", n)
			return aerr
		},
	})
	return c
}

func newAuditKey() *cobra.Command {
	c := &cobra.Command{Use: "key", Short: "Audit signing key"}
	var asJSON bool
	show := &cobra.Command{
		Use:   "show",
		Short: "Print the checkpoint verification (public) key and its fingerprint",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.LoadEnv()
			if err != nil {
				return err
			}
			key, err := auditdb.LoadKey(cfg)
			if err != nil {
				return err
			}
			pub := key.Public().(ed25519.PublicKey)
			pem, err := audit.MarshalPublicKeyPEM(pub)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if asJSON {
				return json.NewEncoder(w).Encode(map[string]string{"key_id": audit.KeyID(pub), "fingerprint": audit.FingerprintDisplay(pub), "public_key_pem": strings.TrimSpace(string(pem))})
			}
			fmt.Fprintf(w, "key id:      %s\nfingerprint: %s\n%s", audit.KeyID(pub), audit.FingerprintDisplay(pub), pem)
			return nil
		},
	}
	show.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	c.AddCommand(show)
	return c
}
