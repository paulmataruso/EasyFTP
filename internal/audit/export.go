// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"time"
)

// ExportFormat identifies the JSONL bundle layout. A bundle is a sequence of
// one JSON object per line, in this order:
//
//	{"kind":"header", ...BundleHeader}
//	{"kind":"checkpoint", ...}          zero or more
//	{"kind":"event", "event": {...}}    ordered by chain_seq
//	{"kind":"footer", ...BundleFooter}
//
// Everything a third party needs to run `easyftp audit verify --bundle` offline
// is inside the file except the public key (obtained out of band, compare its
// fingerprint). The footer lets a verifier detect a truncated file.
const ExportFormat = "easyftp-audit-export/v1"

// BundleHeader describes the chain segment.
type BundleHeader struct {
	Format         string `json:"format"`
	InstallationID string `json:"installation_id,omitempty"`
	Genesis        string `json:"genesis"`         // hex
	FirstSeq       int64  `json:"first_seq"`       // seq of the first event
	FirstPrevHash  string `json:"first_prev_hash"` // hex: genesis when FirstSeq == 1
	ExportedAt     string `json:"exported_at"`
	KeyFingerprint string `json:"key_fingerprint,omitempty"`
}

// BundleFooter closes the bundle.
type BundleFooter struct {
	EventCount    int64  `json:"event_count"`
	LastSeq       int64  `json:"last_seq"`
	LastChainHash string `json:"last_chain_hash"`
}

type wireCheckpoint struct {
	ChainSeq   int64   `json:"chain_seq"`
	ChainHash  string  `json:"chain_hash"`
	CreatedAt  string  `json:"created_at"`
	KeyID      string  `json:"key_id"`
	Signature  string  `json:"signature"`
	AnchorKind *string `json:"anchor_kind"`
	AnchorRef  *string `json:"anchor_ref"`
	AnchoredAt *string `json:"anchored_at"`
}

func (c Checkpoint) wire() wireCheckpoint {
	w := wireCheckpoint{ChainSeq: c.ChainSeq, ChainHash: c.ChainHash.String(), CreatedAt: ts(c.CreatedAt),
		KeyID: c.KeyID, Signature: hex.EncodeToString(c.Signature), AnchorKind: sp(c.AnchorKind), AnchorRef: sp(c.AnchorRef)}
	if !c.AnchoredAt.IsZero() {
		s := ts(c.AnchoredAt)
		w.AnchoredAt = &s
	}
	return w
}

func (w wireCheckpoint) checkpoint() (Checkpoint, error) {
	h, err := ParseHash(w.ChainHash)
	if err != nil {
		return Checkpoint{}, err
	}
	ca, err := parseTS(w.CreatedAt)
	if err != nil {
		return Checkpoint{}, err
	}
	sig, err := hex.DecodeString(w.Signature)
	if err != nil {
		return Checkpoint{}, fmt.Errorf("audit: checkpoint signature: %w", err)
	}
	c := Checkpoint{ChainSeq: w.ChainSeq, ChainHash: h, CreatedAt: ca, KeyID: w.KeyID, Signature: sig,
		AnchorKind: ps(w.AnchorKind), AnchorRef: ps(w.AnchorRef)}
	if w.AnchoredAt != nil {
		if c.AnchoredAt, err = parseTS(*w.AnchoredAt); err != nil {
			return c, err
		}
	}
	return c, nil
}

// ExportWriter streams a bundle. Not safe for concurrent use.
type ExportWriter struct {
	w        *bufio.Writer
	prevSeq  int64
	lastHash Hash
	count    int64
	events   bool
	closed   bool
	err      error
}

// NewExportWriter writes the header. hdr.Format and hdr.ExportedAt are filled
// in when empty. For a segment starting at seq 1, FirstPrevHash defaults to Genesis.
func NewExportWriter(w io.Writer, hdr BundleHeader) (*ExportWriter, error) {
	if hdr.Format == "" {
		hdr.Format = ExportFormat
	}
	if hdr.ExportedAt == "" {
		hdr.ExportedAt = ts(time.Now())
	}
	if hdr.FirstSeq < 1 {
		return nil, errors.New("audit: export: first_seq must be >= 1")
	}
	if hdr.FirstPrevHash == "" && hdr.FirstSeq == 1 {
		hdr.FirstPrevHash = hdr.Genesis
	}
	if _, err := ParseHash(hdr.FirstPrevHash); err != nil {
		return nil, fmt.Errorf("audit: export: first_prev_hash: %w", err)
	}
	if _, err := ParseHash(hdr.Genesis); err != nil {
		return nil, fmt.Errorf("audit: export: genesis: %w", err)
	}
	fp, _ := ParseHash(hdr.FirstPrevHash)
	ew := &ExportWriter{w: bufio.NewWriter(w), prevSeq: hdr.FirstSeq - 1, lastHash: fp}
	ew.line("header", hdr)
	return ew, ew.err
}

func (ew *ExportWriter) line(kind string, v any) {
	if ew.err != nil {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		ew.err = err
		return
	}
	// splice "kind" in front of the object's fields
	var out bytes.Buffer
	out.WriteString(`{"kind":"` + kind + `",`)
	out.Write(b[1:])
	out.WriteByte('\n')
	_, ew.err = ew.w.Write(out.Bytes())
}

// WriteCheckpoint must be called before any event.
func (ew *ExportWriter) WriteCheckpoint(c Checkpoint) error {
	if ew.events {
		return errors.New("audit: export: checkpoints must precede events")
	}
	ew.line("checkpoint", c.wire())
	return ew.err
}

// WriteEvent appends a sealed event; sequence numbers must be contiguous.
func (ew *ExportWriter) WriteEvent(e *Event) error {
	if e.ChainSeq != ew.prevSeq+1 {
		return fmt.Errorf("audit: export: event seq %d, expected %d", e.ChainSeq, ew.prevSeq+1)
	}
	ew.events = true
	ew.prevSeq = e.ChainSeq
	ew.count++
	h, _ := HashFromBytes(e.ChainHash)
	ew.lastHash = h
	ew.line("event", struct {
		Event *Event `json:"event"`
	}{e})
	return ew.err
}

// Close writes the footer and flushes.
func (ew *ExportWriter) Close() error {
	if ew.closed {
		return ew.err
	}
	ew.closed = true
	ew.line("footer", BundleFooter{EventCount: ew.count, LastSeq: ew.prevSeq, LastChainHash: ew.lastHash.String()})
	if ew.err == nil {
		ew.err = ew.w.Flush()
	}
	return ew.err
}

// maxLine bounds a single JSONL record (16 MiB) so hostile input cannot
// exhaust memory.
const maxLine = 16 << 20

func readLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		buf = append(buf, chunk...)
		if len(buf) > maxLine {
			return nil, errors.New("audit: export: record too large")
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF && len(buf) > 0 {
			return nil, io.ErrUnexpectedEOF // last record not newline-terminated: truncated
		}
		if err != nil {
			return nil, err
		}
		return bytes.TrimRight(buf, "\r\n"), nil
	}
}

func decodeKind(line []byte) (string, error) {
	var k struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(line, &k); err != nil {
		return "", fmt.Errorf("audit: export: bad record: %w", err)
	}
	return k.Kind, nil
}

func strictDecode(line []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// Bundle is a parsed bundle prefix (header and checkpoints) plus a lazy
// event stream.
type Bundle struct {
	Header      BundleHeader
	Checkpoints []Checkpoint

	r      *bufio.Reader
	footer *BundleFooter
	// first event line, already read while looking for the end of the checkpoints
	pending []byte
}

// ReadBundle reads the header and checkpoints. Events are then consumed via
// Events(); Footer is available once the stream has been fully read.
func ReadBundle(r io.Reader) (*Bundle, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	b := &Bundle{r: br}
	line, err := readLine(br)
	if err != nil {
		return nil, fmt.Errorf("audit: export: reading header: %w", err)
	}
	if k, err := decodeKind(line); err != nil || k != "header" {
		return nil, errors.New("audit: export: first record must be the header")
	}
	var hdr struct {
		Kind string `json:"kind"`
		BundleHeader
	}
	if err := strictDecode(line, &hdr); err != nil {
		return nil, fmt.Errorf("audit: export: header: %w", err)
	}
	b.Header = hdr.BundleHeader
	if b.Header.Format != ExportFormat {
		return nil, fmt.Errorf("audit: export: unsupported format %q", b.Header.Format)
	}
	for {
		line, err := readLine(br)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return b, nil // no events, no footer: caller's footer check flags it
			}
			return nil, err
		}
		k, err := decodeKind(line)
		if err != nil {
			return nil, err
		}
		if k != "checkpoint" {
			b.pending = line
			return b, nil
		}
		var w struct {
			Kind string `json:"kind"`
			wireCheckpoint
		}
		if err := strictDecode(line, &w); err != nil {
			return nil, fmt.Errorf("audit: export: checkpoint: %w", err)
		}
		c, err := w.checkpoint()
		if err != nil {
			return nil, err
		}
		b.Checkpoints = append(b.Checkpoints, c)
	}
}

// Footer returns the footer once Events() has been drained (nil otherwise).
func (b *Bundle) Footer() *BundleFooter { return b.footer }

// Events streams the events; it ends at the footer. A missing footer or
// non-terminated last line surfaces as an error from the iterator.
func (b *Bundle) Events() iter.Seq2[*Event, error] {
	return func(yield func(*Event, error) bool) {
		for {
			line := b.pending
			b.pending = nil
			if line == nil {
				var err error
				if line, err = readLine(b.r); err != nil {
					if errors.Is(err, io.EOF) {
						yield(nil, errors.New("audit: export: bundle ends without footer (truncated)"))
					} else {
						yield(nil, err)
					}
					return
				}
			}
			k, err := decodeKind(line)
			if err != nil {
				yield(nil, err)
				return
			}
			switch k {
			case "footer":
				var f struct {
					Kind string `json:"kind"`
					BundleFooter
				}
				if err := strictDecode(line, &f); err != nil {
					yield(nil, fmt.Errorf("audit: export: footer: %w", err))
					return
				}
				b.footer = &f.BundleFooter
				return
			case "event":
				var w struct {
					Kind  string `json:"kind"`
					Event Event  `json:"event"`
				}
				dec := json.NewDecoder(bytes.NewReader(line))
				if err := dec.Decode(&w); err != nil {
					yield(nil, fmt.Errorf("audit: export: event: %w", err))
					return
				}
				if !yield(&w.Event, nil) {
					return
				}
			default:
				yield(nil, fmt.Errorf("audit: export: unexpected record kind %q", k))
				return
			}
		}
	}
}

// BundleVerifyOptions tune VerifyBundle.
type BundleVerifyOptions struct {
	// ExpectedGenesis, when set, must equal the bundle's genesis (obtain it
	// out of band from Genesis(installation_id)); otherwise the header's value
	// is trusted for bundles starting at seq 1. Segments that do not start at 1
	// are anchored by their FirstPrevHash, which is only as trustworthy as the
	// checkpoints that cover them.
	ExpectedGenesis *Hash
}

// VerifyBundle verifies a JSONL bundle offline: content hashes, chain links,
// checkpoint signatures and coverage, plus footer consistency (count, last
// sequence, last hash) to catch truncation.
func VerifyBundle(r io.Reader, pub ed25519.PublicKey, o BundleVerifyOptions) (*Report, *BundleHeader, error) {
	b, err := ReadBundle(r)
	if err != nil {
		return nil, nil, err
	}
	hdr := b.Header
	genesis, err := ParseHash(hdr.Genesis)
	if err != nil {
		return nil, &hdr, fmt.Errorf("audit: export: header genesis: %w", err)
	}
	prev, err := ParseHash(hdr.FirstPrevHash)
	if err != nil {
		return nil, &hdr, fmt.Errorf("audit: export: header first_prev_hash: %w", err)
	}
	if hdr.FirstSeq < 1 {
		return nil, &hdr, errors.New("audit: export: header first_seq must be >= 1")
	}
	var pre []Failure
	if o.ExpectedGenesis != nil && *o.ExpectedGenesis != genesis {
		pre = append(pre, Failure{KindChainHashMismatch, 1, "bundle genesis differs from the expected genesis"})
	}
	if hdr.FirstSeq == 1 && prev != genesis {
		pre = append(pre, Failure{KindChainHashMismatch, 1, "first_prev_hash is not the genesis hash"})
	}
	opts := Options{Genesis: genesis}
	if hdr.FirstSeq > 1 {
		opts.StartSeq, opts.StartHash = hdr.FirstSeq-1, prev
	}
	rep, verr := Verify(b.Events(), b.Checkpoints, pub, opts)
	if rep == nil {
		return nil, &hdr, verr
	}
	if verr != nil {
		// a truncated / unreadable stream is a verification failure, not just an I/O error
		rep.Failures = append(rep.Failures, Failure{KindTruncated, rep.LastVerifiedSeq + 1, verr.Error()})
		verr = nil
	}
	rep.Failures = append(rep.Failures, pre...)
	if f := b.Footer(); f != nil {
		if f.EventCount != rep.EventsChecked || f.LastSeq != rep.LastVerifiedSeq || f.LastChainHash != rep.LastVerifiedHash {
			rep.Failures = append(rep.Failures, Failure{KindTruncated, rep.LastVerifiedSeq + 1,
				fmt.Sprintf("footer says %d events ending at seq %d; verified %d ending at %d", f.EventCount, f.LastSeq, rep.EventsChecked, rep.LastVerifiedSeq)})
		}
	}
	sortFailures(rep)
	rep.OK = len(rep.Failures) == 0
	if rep.OK {
		rep.FirstBadSeq = 0
	}
	return rep, &hdr, verr
}
