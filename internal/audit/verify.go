// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"iter"
	"sort"
)

// FailureKind classifies a verification failure.
type FailureKind string

const (
	KindGap                 FailureKind = "gap"                   // chain_seq jumps forward: deleted event(s)
	KindReorder             FailureKind = "reorder"               // out of order or duplicated sequence number
	KindContentHashMismatch FailureKind = "content_hash_mismatch" // stored content_hash != recomputed: edited fields
	KindChainHashMismatch   FailureKind = "chain_hash_mismatch"   // prev/chain hash does not link: insertion, edit, recomputation
	KindBadSignature        FailureKind = "bad_signature"         // checkpoint signature invalid / unknown key
	KindCheckpointMismatch  FailureKind = "checkpoint_mismatch"   // chain does not pass through a signed checkpoint
	KindTruncated           FailureKind = "truncated"             // a signed checkpoint lies beyond the end of the chain
	KindMalformed           FailureKind = "malformed"             // unsealed or structurally invalid event
)

// Failure is one detected problem. Seq is the first sequence number affected
// (for a gap, the first missing one).
type Failure struct {
	Kind   FailureKind `json:"kind"`
	Seq    int64       `json:"seq"`
	Detail string      `json:"detail"`
}

// Report is the outcome of Verify.
type Report struct {
	OK bool `json:"ok"`
	// FirstBadSeq is the smallest failing sequence number (0 when OK).
	FirstBadSeq int64     `json:"first_bad_seq"`
	Failures    []Failure `json:"failures"`

	EventsChecked    int64  `json:"events_checked"`
	LastVerifiedSeq  int64  `json:"last_verified_seq"` // last event of the contiguous verified prefix
	LastVerifiedHash string `json:"last_verified_hash"`

	CheckpointsTotal      int `json:"checkpoints_total"`
	CheckpointsVerified   int `json:"checkpoints_verified"`   // signature valid AND chain passes through it
	CheckpointsUnverified int `json:"checkpoints_unverified"` // outside the verified range / after a failure
	// LastVerifiedCheckpoint is the highest-sequence fully verified checkpoint.
	LastVerifiedCheckpoint *Checkpoint `json:"-"`
	KeyFingerprint         string      `json:"key_fingerprint,omitempty"`
}

// Result maps to audit.verification_runs.result.
func (r *Report) Result() string {
	if r.OK {
		return "ok"
	}
	return "mismatch"
}

// Options configure Verify.
type Options struct {
	// Genesis is the chain origin (see Genesis). Used when StartSeq == 0.
	Genesis Hash
	// StartSeq/StartHash let verification begin mid-chain (--from SEQ): the
	// first event must have ChainSeq == StartSeq+1 and PrevHash == StartHash.
	// StartHash must come from a trusted source (e.g. a verified checkpoint).
	StartSeq  int64
	StartHash Hash
	// ToSeq stops verification after that sequence (0 = until the iterator ends).
	// Checkpoints beyond ToSeq are then reported as unverified, not truncated.
	ToSeq int64
}

// Events adapts a slice to the iterator Verify consumes.
func Events(es []*Event) iter.Seq2[*Event, error] {
	return func(yield func(*Event, error) bool) {
		for _, e := range es {
			if !yield(e, nil) {
				return
			}
		}
	}
}

// Verify checks, in one streaming pass over events ordered by chain_seq:
//
//  1. content_hash equals SHA-256(JCS(content)) recomputed from the fields;
//  2. chain_seq is gapless and in order, and prev/chain hashes link;
//  3. every checkpoint signature is valid under pub;
//  4. the chain passes through every checkpoint inside the verified range, and
//     no signed checkpoint lies beyond the end of the chain.
//
// It stops reading at the first chain failure (nothing after it can be
// trusted) but still checks all checkpoint signatures. The returned error is
// non-nil only for misuse or an iterator error; tampering is reported in the
// Report. The iterator must yield sealed events only.
func Verify(events iter.Seq2[*Event, error], checkpoints []Checkpoint, pub ed25519.PublicKey, opts Options) (*Report, error) {
	rep := &Report{CheckpointsTotal: len(checkpoints)}
	if len(checkpoints) > 0 {
		if len(pub) != ed25519.PublicKeySize {
			return nil, errors.New("audit: verify: a valid public key is required to check checkpoints")
		}
	}
	if len(pub) == ed25519.PublicKeySize {
		rep.KeyFingerprint = Fingerprint(pub)
	}
	if opts.ToSeq != 0 && opts.ToSeq <= opts.StartSeq {
		return nil, errors.New("audit: verify: ToSeq must exceed StartSeq")
	}

	start := opts.StartHash
	if opts.StartSeq == 0 {
		start = opts.Genesis
	}
	prev := start
	last := opts.StartSeq
	rep.LastVerifiedSeq, rep.LastVerifiedHash = last, prev.String()

	fail := func(k FailureKind, seq int64, f string, a ...any) {
		rep.Failures = append(rep.Failures, Failure{k, seq, fmt.Sprintf(f, a...)})
	}

	// Checkpoints: signatures first; index the ones the chain pass can match.
	cps := append([]Checkpoint(nil), checkpoints...)
	sort.SliceStable(cps, func(i, j int) bool { return cps[i].ChainSeq < cps[j].ChainSeq })
	pending := map[int64][]int{}
	for i := range cps {
		if err := cps[i].VerifySignature(pub); err != nil {
			fail(KindBadSignature, cps[i].ChainSeq, "checkpoint %d: %v", cps[i].ChainSeq, err)
			continue
		}
		pending[cps[i].ChainSeq] = append(pending[cps[i].ChainSeq], i)
	}
	verifiedCP := make([]bool, len(cps))
	matchCP := func(seq int64, h Hash) {
		for _, i := range pending[seq] {
			if cps[i].ChainHash != h {
				fail(KindCheckpointMismatch, seq, "chain hash %s != signed checkpoint hash %s", h, cps[i].ChainHash)
			} else {
				verifiedCP[i] = true
			}
		}
		delete(pending, seq)
	}
	// A checkpoint exactly at the trusted start point.
	if opts.StartSeq > 0 {
		matchCP(opts.StartSeq, start)
	}

	next, stop := iter.Pull2(events)
	defer stop()
	chainFailed := false
	var iterErr error

loop:
	for {
		var e *Event
		var err error
		var ok bool
		e, err, ok = next()
		if err != nil {
			iterErr = err
			break
		}
		if !ok {
			break
		}
		if e == nil {
			fail(KindMalformed, last+1, "nil event")
			chainFailed = true
			break
		}
		if opts.ToSeq != 0 && e.ChainSeq > opts.ToSeq {
			break
		}
		want := last + 1
		switch {
		case e.ChainSeq == 0:
			fail(KindMalformed, want, "unsealed event %s in sealed stream", e.ID)
			chainFailed = true
			break loop
		case e.ChainSeq > want:
			// Distinguish a missing event from two events swapped: peek one ahead.
			n, nerr, nok := next()
			if nerr == nil && nok && n != nil && n.ChainSeq == want {
				fail(KindReorder, want, "event with seq %d appears before seq %d", e.ChainSeq, want)
			} else {
				fail(KindGap, want, "expected seq %d, found %d (%d event(s) missing)", want, e.ChainSeq, e.ChainSeq-want)
			}
			chainFailed = true
			break loop
		case e.ChainSeq < want:
			fail(KindReorder, want, "expected seq %d, found %d (duplicate or out of order)", want, e.ChainSeq)
			chainFailed = true
			break loop
		}

		content, cerr := e.ComputeContentHash()
		stored, serr := HashFromBytes(e.ContentHash)
		switch {
		case serr != nil:
			fail(KindMalformed, want, "content_hash: %v", serr)
			chainFailed = true
			break loop
		case cerr != nil:
			fail(KindContentHashMismatch, want, "content not canonicalisable: %v", cerr)
			chainFailed = true
			break loop
		case content != stored:
			fail(KindContentHashMismatch, want, "stored content_hash %s != recomputed %s", stored, content)
			chainFailed = true
			break loop
		}
		h, herr := ComputeEntryHash(prev, stored, want, e.RecordedAt, e.ID)
		if herr != nil {
			fail(KindMalformed, want, "%v", herr)
			chainFailed = true
			break
		}
		if !hashEqual(e.PrevHash, prev[:]) {
			fail(KindChainHashMismatch, want, "prev_hash does not equal previous chain_hash")
			chainFailed = true
			break
		}
		if !hashEqual(e.ChainHash, h[:]) {
			fail(KindChainHashMismatch, want, "chain_hash %x != recomputed %s", e.ChainHash, h)
			chainFailed = true
			break
		}
		prev, last = h, want
		rep.EventsChecked++
		rep.LastVerifiedSeq, rep.LastVerifiedHash = last, prev.String()
		matchCP(last, prev)
	}
	if iterErr != nil {
		sortFailures(rep)
		return rep, fmt.Errorf("audit: verify: reading events: %w", iterErr)
	}

	// Remaining checkpoints are beyond what we verified.
	if !chainFailed && opts.ToSeq == 0 {
		for _, idxs := range pending {
			for _, i := range idxs {
				if cps[i].ChainSeq > last {
					fail(KindTruncated, cps[i].ChainSeq, "signed checkpoint at seq %d but chain ends at %d", cps[i].ChainSeq, last)
				}
			}
		}
	}
	for i := range cps {
		if verifiedCP[i] {
			rep.CheckpointsVerified++
			if rep.LastVerifiedCheckpoint == nil || cps[i].ChainSeq >= rep.LastVerifiedCheckpoint.ChainSeq {
				c := cps[i]
				rep.LastVerifiedCheckpoint = &c
			}
		}
	}
	rep.CheckpointsUnverified = len(cps) - rep.CheckpointsVerified
	// A checkpoint whose own signature/match already failed is counted as a failure, too.
	sortFailures(rep)
	rep.OK = len(rep.Failures) == 0
	if !rep.OK {
		rep.FirstBadSeq = rep.Failures[0].Seq
	}
	return rep, nil
}

func sortFailures(r *Report) {
	sort.SliceStable(r.Failures, func(i, j int) bool { return r.Failures[i].Seq < r.Failures[j].Seq })
	if len(r.Failures) > 0 {
		r.FirstBadSeq = r.Failures[0].Seq
	}
}
