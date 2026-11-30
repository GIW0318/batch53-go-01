package task

import (
	"errors"
	"fmt"
	"testing"

	impl "gsb/batch53-go-game-av-04"
)

func baseForensicConfig() impl.ForensicConfig {
	return impl.ForensicConfig{
		MaxPayloadBits:      8,
		MaxPerSegment:       4,
		MinRedundancy:       3,
		MaxActiveSessions:   4,
		MaxConflictRecords:  4,
		MaxFramesPerSegment: 100,
		MaxSegments:         8,
		MinConfidence:       0.5,
	}
}

var forensicBits = []uint8{1, 0, 1, 1}

func issueOK(t *testing.T, e *impl.ForensicMarkEmbedder, session string, output int) impl.Payload {
	t.Helper()
	p, err := e.IssuePayload(session, output, forensicBits)
	if err != nil {
		t.Fatalf("IssuePayload(%s,%d) failed: %v", session, output, err)
	}
	return p
}

func planOK(t *testing.T, e *impl.ForensicMarkEmbedder, payloadID string, segments int) []impl.SegmentMark {
	t.Helper()
	marks, err := e.PlanSegments(payloadID, segments)
	if err != nil {
		t.Fatalf("PlanSegments(%s,%d) failed: %v", payloadID, segments, err)
	}
	return marks
}

func votesFor(payloadID string, positions ...int) []impl.Vote {
	votes := make([]impl.Vote, 0, len(positions))
	for i, pos := range positions {
		votes = append(votes, impl.Vote{
			PayloadID:  payloadID,
			Segment:    i,
			Position:   pos,
			Confidence: 0.9,
			InFrame:    true,
		})
	}
	return votes
}

func TestIssuePayloadRejectsInvalidInputs(t *testing.T) {
	e := impl.NewForensicMarkEmbedder(baseForensicConfig())
	if _, err := e.IssuePayload("  ", 0, forensicBits); !errors.Is(err, impl.ErrInvalidSession) {
		t.Fatalf("blank session error = %v, want ErrInvalidSession", err)
	}
	if _, err := e.IssuePayload("s1", -1, forensicBits); !errors.Is(err, impl.ErrInvalidOutput) {
		t.Fatalf("negative output error = %v, want ErrInvalidOutput", err)
	}
	if _, err := e.IssuePayload("s1", 0, nil); !errors.Is(err, impl.ErrInvalidPayload) {
		t.Fatalf("empty bits error = %v, want ErrInvalidPayload", err)
	}
	if _, err := e.IssuePayload("s1", 0, make([]uint8, 9)); !errors.Is(err, impl.ErrInvalidPayload) {
		t.Fatalf("oversized bits error = %v, want ErrInvalidPayload", err)
	}
	if _, err := e.IssuePayload("s1", 0, []uint8{2}); !errors.Is(err, impl.ErrInvalidPayload) {
		t.Fatalf("non binary bits error = %v, want ErrInvalidPayload", err)
	}
}

func TestIssuePayloadRejectsDuplicate(t *testing.T) {
	e := impl.NewForensicMarkEmbedder(baseForensicConfig())
	p := issueOK(t, e, "session-a", 0)
	if _, err := e.IssuePayload("session-a", 0, forensicBits); !errors.Is(err, impl.ErrDuplicateIssue) {
		t.Fatalf("duplicate issue error = %v, want ErrDuplicateIssue", err)
	}
	st, err := e.Query(p.ID)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if st.Payload.Session != "session-a" || st.Payload.Output != 0 || st.Payload.Generation <= 0 {
		t.Fatalf("payload state = %+v", st.Payload)
	}
	if st.Embedded != 0 || st.Segments != 0 {
		t.Fatalf("fresh payload embedded/segments = %d/%d", st.Embedded, st.Segments)
	}
}

func TestIssuePayloadSessionLimit(t *testing.T) {
	cfg := baseForensicConfig()
	cfg.MaxActiveSessions = 2
	e := impl.NewForensicMarkEmbedder(cfg)
	issueOK(t, e, "session-a", 0)
	issueOK(t, e, "session-b", 0)
	if _, err := e.IssuePayload("session-c", 0, forensicBits); !errors.Is(err, impl.ErrSessionLimit) {
		t.Fatalf("third session error = %v, want ErrSessionLimit", err)
	}
	issueOK(t, e, "session-a", 1)
}

func TestVerifyDetectsTampering(t *testing.T) {
	e := impl.NewForensicMarkEmbedder(baseForensicConfig())
	p := issueOK(t, e, "session-a", 0)
	ok, err := e.Verify(p.ID, forensicBits)
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if !ok {
		t.Fatalf("Verify rejected the issued bits")
	}
	tampered := append([]uint8(nil), forensicBits...)
	tampered[0] ^= 1
	ok, err = e.Verify(p.ID, tampered)
	if err != nil {
		t.Fatalf("Verify tampered failed: %v", err)
	}
	if ok {
		t.Fatalf("Verify accepted tampered bits")
	}
	if _, err := e.Verify("missing", forensicBits); !errors.Is(err, impl.ErrUnknownPayload) {
		t.Fatalf("unknown payload error = %v, want ErrUnknownPayload", err)
	}
}

func TestPlanSegmentsValidatesCount(t *testing.T) {
	e := impl.NewForensicMarkEmbedder(baseForensicConfig())
	p := issueOK(t, e, "session-a", 0)
	if _, err := e.PlanSegments(p.ID, 0); !errors.Is(err, impl.ErrInvalidSegments) {
		t.Fatalf("zero segments error = %v, want ErrInvalidSegments", err)
	}
	if _, err := e.PlanSegments(p.ID, 9); !errors.Is(err, impl.ErrInvalidSegments) {
		t.Fatalf("too many segments error = %v, want ErrInvalidSegments", err)
	}
}

func TestPlanSegmentsCoversPayload(t *testing.T) {
	cfg := baseForensicConfig()
	cfg.MaxPerSegment = 2
	cfg.MinRedundancy = 3
	e := impl.NewForensicMarkEmbedder(cfg)
	p := issueOK(t, e, "session-a", 0)
	marks := planOK(t, e, p.ID, 3)
	if len(marks) != 3 {
		t.Fatalf("marks = %d, want 3", len(marks))
	}
	copies := 0
	for i, m := range marks {
		if m.Segment != i {
			t.Fatalf("mark %d segment = %d", i, m.Segment)
		}
		if m.PayloadID != p.ID {
			t.Fatalf("mark %d payload = %s, want %s", i, m.PayloadID, p.ID)
		}
		if len(m.Positions) != 2 || m.Copies != 2 {
			t.Fatalf("mark %d positions/copies = %d/%d, want 2/2", i, len(m.Positions), m.Copies)
		}
		copies += m.Copies
	}
	if copies < cfg.MinRedundancy {
		t.Fatalf("copies = %d, want at least %d", copies, cfg.MinRedundancy)
	}
}

func TestPlanSegmentsRequiresRedundancy(t *testing.T) {
	cfg := baseForensicConfig()
	cfg.MaxPerSegment = 1
	cfg.MinRedundancy = 5
	e := impl.NewForensicMarkEmbedder(cfg)
	p := issueOK(t, e, "session-a", 0)
	if _, err := e.PlanSegments(p.ID, 3); !errors.Is(err, impl.ErrInsufficientRedundancy) {
		t.Fatalf("insufficient copies error = %v, want ErrInsufficientRedundancy", err)
	}
}

func TestEmbedValidatesFrameAndStrength(t *testing.T) {
	e := impl.NewForensicMarkEmbedder(baseForensicConfig())
	p := issueOK(t, e, "session-a", 0)
	planOK(t, e, p.ID, 2)

	if err := e.Embed(p.ID, 0, -1, 50); !errors.Is(err, impl.ErrFrameOutOfRange) {
		t.Fatalf("negative frame error = %v, want ErrFrameOutOfRange", err)
	}
	if err := e.Embed(p.ID, 0, 100, 50); !errors.Is(err, impl.ErrFrameOutOfRange) {
		t.Fatalf("frame at limit error = %v, want ErrFrameOutOfRange", err)
	}
	if err := e.Embed(p.ID, 0, 0, 0); !errors.Is(err, impl.ErrInvalidStrength) {
		t.Fatalf("zero strength error = %v, want ErrInvalidStrength", err)
	}
	if err := e.Embed(p.ID, 0, 0, impl.MaxEmbedStrength+1); !errors.Is(err, impl.ErrInvalidStrength) {
		t.Fatalf("oversized strength error = %v, want ErrInvalidStrength", err)
	}
	if st, err := e.Query(p.ID); err != nil || st.Embedded != 0 {
		t.Fatalf("embedded after rejected calls = %d (err %v), want 0", st.Embedded, err)
	}
}

func TestEmbedUnknownPayload(t *testing.T) {
	e := impl.NewForensicMarkEmbedder(baseForensicConfig())
	if err := e.Embed("missing", 0, 0, 50); !errors.Is(err, impl.ErrUnknownPayload) {
		t.Fatalf("embed unknown error = %v, want ErrUnknownPayload", err)
	}
}

func TestEmbedRejectsSegmentOverflow(t *testing.T) {
	cfg := baseForensicConfig()
	cfg.MaxPerSegment = 2
	e := impl.NewForensicMarkEmbedder(cfg)
	p := issueOK(t, e, "session-a", 0)
	planOK(t, e, p.ID, 2)

	for _, frame := range []int{0, 1} {
		if err := e.Embed(p.ID, 0, frame, 50); err != nil {
			t.Fatalf("Embed(frame=%d) failed: %v", frame, err)
		}
	}
	if err := e.Embed(p.ID, 0, 2, 50); !errors.Is(err, impl.ErrSegmentFull) {
		t.Fatalf("overflow error = %v, want ErrSegmentFull", err)
	}
	st, err := e.Query(p.ID)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if st.Embedded != 2 {
		t.Fatalf("embedded = %d, want 2", st.Embedded)
	}
}

func TestExtractDecidesWithEnoughVotes(t *testing.T) {
	e := impl.NewForensicMarkEmbedder(baseForensicConfig())
	p := issueOK(t, e, "session-a", 0)
	planOK(t, e, p.ID, 4)

	votes := votesFor(p.ID, 0, 0, 0)
	votes = append(votes, votes[0])
	report, err := e.Extract(votes)
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if report.Counted != 3 {
		t.Fatalf("counted = %d, want 3", report.Counted)
	}
	if report.Required != 3 {
		t.Fatalf("required = %d, want 3", report.Required)
	}
	if !report.Decided || report.PayloadID != p.ID {
		t.Fatalf("report = %+v, want decided payload %s", report, p.ID)
	}
}

func TestExtractIgnoresLowConfidence(t *testing.T) {
	e := impl.NewForensicMarkEmbedder(baseForensicConfig())
	p := issueOK(t, e, "session-a", 0)
	planOK(t, e, p.ID, 4)

	votes := votesFor(p.ID, 0, 0, 0)
	for i := 0; i < 2; i++ {
		votes = append(votes, impl.Vote{
			PayloadID:  p.ID,
			Segment:    3,
			Position:   i,
			Confidence: 0.1,
			InFrame:    true,
		})
	}
	report, err := e.Extract(votes)
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if report.Counted != 3 {
		t.Fatalf("counted = %d, want 3", report.Counted)
	}
	if !report.Decided {
		t.Fatalf("report = %+v, want decided from high confidence votes", report)
	}
}

func TestResolveConflictByVotes(t *testing.T) {
	cfg := baseForensicConfig()
	cfg.MinRedundancy = 2
	e := impl.NewForensicMarkEmbedder(cfg)
	p1 := issueOK(t, e, "session-a", 0)
	p2 := issueOK(t, e, "session-b", 0)
	planOK(t, e, p1.ID, 3)
	planOK(t, e, p2.ID, 3)
	if _, err := e.Extract(votesFor(p1.ID, 0, 0, 0)); err != nil {
		t.Fatalf("Extract p1 failed: %v", err)
	}
	if _, err := e.Extract(votesFor(p2.ID, 0, 0)); err != nil {
		t.Fatalf("Extract p2 failed: %v", err)
	}
	winner, err := e.ResolveConflict(p1.ID, p2.ID)
	if err != nil {
		t.Fatalf("ResolveConflict failed: %v", err)
	}
	if winner != p1.ID {
		t.Fatalf("winner = %s, want %s", winner, p1.ID)
	}
	if _, err := e.ResolveConflict(p1.ID, "missing"); !errors.Is(err, impl.ErrUnknownPayload) {
		t.Fatalf("unknown conflict error = %v, want ErrUnknownPayload", err)
	}

	f := impl.NewForensicMarkEmbedder(cfg)
	q1 := issueOK(t, f, "session-c", 0)
	q2 := issueOK(t, f, "session-d", 0)
	planOK(t, f, q1.ID, 3)
	planOK(t, f, q2.ID, 3)
	if _, err := f.Extract(votesFor(q1.ID, 0, 0)); err != nil {
		t.Fatalf("Extract q1 failed: %v", err)
	}
	if _, err := f.Extract(votesFor(q2.ID, 0, 0)); err != nil {
		t.Fatalf("Extract q2 failed: %v", err)
	}
	if _, err := f.ResolveConflict(q1.ID, q2.ID); !errors.Is(err, impl.ErrConflictTie) {
		t.Fatalf("tie error = %v, want ErrConflictTie", err)
	}
	if len(f.Conflicts()) < 1 {
		t.Fatalf("conflict table is empty after tie")
	}
}

func TestSnapshotRestorePreservesLedger(t *testing.T) {
	e := impl.NewForensicMarkEmbedder(baseForensicConfig())
	p := issueOK(t, e, "session-a", 0)
	planOK(t, e, p.ID, 3)
	for _, frame := range []int{0, 1} {
		if err := e.Embed(p.ID, 0, frame, 50); err != nil {
			t.Fatalf("Embed failed: %v", err)
		}
	}
	if _, err := e.Extract(votesFor(p.ID, 0, 0, 0)); err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	before, err := e.Query(p.ID)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	data, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	q := impl.NewForensicMarkEmbedder(baseForensicConfig())
	if err := q.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	after, err := q.Query(p.ID)
	if err != nil {
		t.Fatalf("Query after restore failed: %v", err)
	}
	if after.Payload.Session != before.Payload.Session || after.Segments != 3 {
		t.Fatalf("restored state = %+v, want session %s and 3 segments", after, before.Payload.Session)
	}
	if after.Embedded != 2 || after.Votes != 3 || !after.Decided {
		t.Fatalf("restored counters = embedded %d votes %d decided %v", after.Embedded, after.Votes, after.Decided)
	}
	copies, err := q.Redundancy(p.ID)
	if err != nil {
		t.Fatalf("Redundancy failed: %v", err)
	}
	if copies != 2 {
		t.Fatalf("copies = %d, want 2", copies)
	}
}

func TestConcurrentIssueEnforcesSessionLimit(t *testing.T) {
	cfg := baseForensicConfig()
	cfg.MaxActiveSessions = 4
	e := impl.NewForensicMarkEmbedder(cfg)

	type result struct {
		err error
	}
	results := make(chan result, 8)
	for i := 0; i < 8; i++ {
		session := fmt.Sprintf("session-%d", i)
		go func() {
			_, err := e.IssuePayload(session, 0, forensicBits)
			results <- result{err: err}
		}()
	}

	success := 0
	limit := 0
	for i := 0; i < 8; i++ {
		r := <-results
		switch {
		case r.err == nil:
			success++
		case errors.Is(r.err, impl.ErrSessionLimit):
			limit++
		default:
			t.Fatalf("unexpected issue error: %v", r.err)
		}
	}
	if success != 4 {
		t.Fatalf("successful issues = %d, want 4", success)
	}
	if limit != 4 {
		t.Fatalf("limited issues = %d, want 4", limit)
	}
}
