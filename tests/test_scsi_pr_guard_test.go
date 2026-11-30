package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-safety-sys2-05"
)

func newPrGuard(t *testing.T, maxRegistrants int) *impl.PersistentReservationGuard {
	t.Helper()
	g := impl.NewPersistentReservationGuard(impl.GuardConfig{MaxRegistrantsPerLUN: maxRegistrants, MaxReservationRecords: 4})
	if g == nil {
		t.Fatalf("NewPersistentReservationGuard returned nil")
	}
	return g
}

func registerHost(t *testing.T, g *impl.PersistentReservationGuard, lun, host string, key uint64) impl.Registration {
	t.Helper()
	reg, err := g.Register(lun, host, key, "/dev/mapper/"+host)
	if err != nil {
		t.Fatalf("Register(%s,%s,%d) failed: %v", lun, host, key, err)
	}
	return reg
}

func reserveHost(t *testing.T, g *impl.PersistentReservationGuard, lun, host string, key uint64, resType string) impl.Reservation {
	t.Helper()
	res, err := g.Reserve(lun, host, key, resType)
	if err != nil {
		t.Fatalf("Reserve(%s,%s) failed: %v", lun, host, err)
	}
	return res
}

func TestRegisterBindsKeyAndPath(t *testing.T) {
	g := newPrGuard(t, 4)
	reg := registerHost(t, g, "lun-0", "host-a", 100)

	if reg.LUN != "lun-0" || reg.Host != "host-a" || reg.Key != 100 || reg.Path != "/dev/mapper/host-a" {
		t.Fatalf("registration = %+v", reg)
	}
	regs := g.Registrants("lun-0")
	if len(regs) != 1 || regs[0] != "host-a" {
		t.Fatalf("registrants = %v, want [host-a]", regs)
	}
	st := g.Stats()
	if st.LUNs != 1 || st.Registrants != 1 || st.Reserved != 0 {
		t.Fatalf("stats = %+v, want one lun with one registrant", st)
	}
}

func TestRegisterRejectsInvalidFields(t *testing.T) {
	g := newPrGuard(t, 4)

	if _, err := g.Register(" ", "host-a", 100, "/dev/mapper/a"); !errors.Is(err, impl.ErrInvalidRegistration) {
		t.Fatalf("blank lun error = %v, want ErrInvalidRegistration", err)
	}
	if _, err := g.Register("lun-0", "host-a", 0, "/dev/mapper/a"); !errors.Is(err, impl.ErrInvalidRegistration) {
		t.Fatalf("zero key error = %v, want ErrInvalidRegistration", err)
	}
	if st := g.Stats(); st.LUNs != 0 || st.Registrants != 0 {
		t.Fatalf("stats after rejected registrations = %+v, want empty", st)
	}
}

func TestRegisterRejectsKeyConflict(t *testing.T) {
	g := newPrGuard(t, 4)
	registerHost(t, g, "lun-0", "host-a", 100)

	if _, err := g.Register("lun-0", "host-b", 100, "/dev/mapper/b"); !errors.Is(err, impl.ErrKeyConflict) {
		t.Fatalf("duplicate key error = %v, want ErrKeyConflict", err)
	}
	regs := g.Registrants("lun-0")
	if len(regs) != 1 || regs[0] != "host-a" {
		t.Fatalf("registrants after conflict = %v, want [host-a]", regs)
	}
}

func TestRegisterEnforcesRegistrantLimit(t *testing.T) {
	g := newPrGuard(t, 2)
	registerHost(t, g, "lun-0", "host-a", 100)
	registerHost(t, g, "lun-0", "host-b", 200)

	if _, err := g.Register("lun-0", "host-c", 300, "/dev/mapper/c"); !errors.Is(err, impl.ErrRegistrantLimit) {
		t.Fatalf("third registrant error = %v, want ErrRegistrantLimit", err)
	}
	regs := g.Registrants("lun-0")
	if len(regs) != 2 {
		t.Fatalf("registrants = %v, want two", regs)
	}
	if st := g.Stats(); st.Registrants != 2 {
		t.Fatalf("stats = %+v, want two registrants", st)
	}
}

func TestReserveRequiresRegistration(t *testing.T) {
	g := newPrGuard(t, 4)
	registerHost(t, g, "lun-0", "host-a", 100)

	if _, err := g.Reserve("lun-0", "host-b", 200, impl.ReservationWriteExclusive); !errors.Is(err, impl.ErrNotRegistered) {
		t.Fatalf("unregistered reserve error = %v, want ErrNotRegistered", err)
	}
	if _, err := g.Holder("lun-0"); !errors.Is(err, impl.ErrNoReservation) {
		t.Fatalf("holder after rejected reserve error = %v, want ErrNoReservation", err)
	}
}

func TestReserveCreatesGenerationOneReservation(t *testing.T) {
	g := newPrGuard(t, 4)
	registerHost(t, g, "lun-0", "host-a", 100)

	res := reserveHost(t, g, "lun-0", "host-a", 100, impl.ReservationWriteExclusive)
	if res.LUN != "lun-0" || res.Holder != "host-a" || res.Key != 100 || res.Type != impl.ReservationWriteExclusive {
		t.Fatalf("reservation = %+v", res)
	}
	if res.Generation != 1 {
		t.Fatalf("reservation generation = %d, want 1", res.Generation)
	}
	gen, err := g.Generation("lun-0")
	if err != nil {
		t.Fatalf("Generation failed: %v", err)
	}
	if gen != 1 {
		t.Fatalf("generation = %d, want 1", gen)
	}
	holder, err := g.Holder("lun-0")
	if err != nil || holder != "host-a" {
		t.Fatalf("holder = %q err=%v, want host-a", holder, err)
	}
	if st := g.Stats(); st.Reserved != 1 {
		t.Fatalf("stats = %+v, want one reserved lun", st)
	}
}

func TestReserveRejectsUnknownType(t *testing.T) {
	g := newPrGuard(t, 4)
	registerHost(t, g, "lun-0", "host-a", 100)

	if _, err := g.Reserve("lun-0", "host-a", 100, "chaos-write"); !errors.Is(err, impl.ErrInvalidReservationType) {
		t.Fatalf("unknown type error = %v, want ErrInvalidReservationType", err)
	}
	gen, err := g.Generation("lun-0")
	if err != nil {
		t.Fatalf("Generation failed: %v", err)
	}
	if gen != 0 {
		t.Fatalf("generation after rejected reserve = %d, want 0", gen)
	}
}

func TestReserveRejectsSecondHolder(t *testing.T) {
	g := newPrGuard(t, 4)
	registerHost(t, g, "lun-0", "host-a", 100)
	registerHost(t, g, "lun-0", "host-b", 200)
	reserveHost(t, g, "lun-0", "host-a", 100, impl.ReservationExclusiveAccess)

	if _, err := g.Reserve("lun-0", "host-b", 200, impl.ReservationExclusiveAccess); !errors.Is(err, impl.ErrReservationExists) {
		t.Fatalf("second holder error = %v, want ErrReservationExists", err)
	}
	holder, err := g.Holder("lun-0")
	if err != nil || holder != "host-a" {
		t.Fatalf("holder = %q err=%v, want host-a", holder, err)
	}
}

func TestReleaseBumpsGeneration(t *testing.T) {
	g := newPrGuard(t, 4)
	registerHost(t, g, "lun-0", "host-a", 100)
	reserveHost(t, g, "lun-0", "host-a", 100, impl.ReservationWriteExclusive)

	gen, err := g.Release("lun-0", "host-a", 100)
	if err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if gen != 2 {
		t.Fatalf("release generation = %d, want 2", gen)
	}
	current, err := g.Generation("lun-0")
	if err != nil {
		t.Fatalf("Generation failed: %v", err)
	}
	if current != 2 {
		t.Fatalf("current generation = %d, want 2", current)
	}
	if _, err := g.Holder("lun-0"); !errors.Is(err, impl.ErrNoReservation) {
		t.Fatalf("holder after release error = %v, want ErrNoReservation", err)
	}
}

func TestReleaseRejectsNonHolder(t *testing.T) {
	g := newPrGuard(t, 4)
	registerHost(t, g, "lun-0", "host-a", 100)
	registerHost(t, g, "lun-0", "host-b", 200)
	reserveHost(t, g, "lun-0", "host-a", 100, impl.ReservationWriteExclusive)

	if _, err := g.Release("lun-0", "host-b", 200); !errors.Is(err, impl.ErrNotHolder) {
		t.Fatalf("non holder release error = %v, want ErrNotHolder", err)
	}
	holder, err := g.Holder("lun-0")
	if err != nil || holder != "host-a" {
		t.Fatalf("holder after rejected release = %q err=%v, want host-a", holder, err)
	}
	gen, err := g.Generation("lun-0")
	if err != nil || gen != 1 {
		t.Fatalf("generation after rejected release = %d err=%v, want 1", gen, err)
	}
}

func TestPreemptBumpsGenerationAndReplacesHolder(t *testing.T) {
	g := newPrGuard(t, 4)
	registerHost(t, g, "lun-0", "host-a", 100)
	registerHost(t, g, "lun-0", "host-b", 200)
	reserveHost(t, g, "lun-0", "host-a", 100, impl.ReservationWriteExclusive)

	result, err := g.Preempt("lun-0", "host-b", 200)
	if err != nil {
		t.Fatalf("Preempt failed: %v", err)
	}
	if result.Generation != 2 {
		t.Fatalf("preempt generation = %d, want 2", result.Generation)
	}
	if len(result.Removed) != 1 || result.Removed[0] != "host-a" {
		t.Fatalf("removed hosts = %v, want [host-a]", result.Removed)
	}
	if len(result.Remaining) != 1 || result.Remaining[0] != "host-b" {
		t.Fatalf("remaining hosts = %v, want [host-b]", result.Remaining)
	}
	holder, err := g.Holder("lun-0")
	if err != nil || holder != "host-b" {
		t.Fatalf("holder after preempt = %q err=%v, want host-b", holder, err)
	}
	regs := g.Registrants("lun-0")
	if len(regs) != 1 || regs[0] != "host-b" {
		t.Fatalf("registrants after preempt = %v, want [host-b]", regs)
	}
}

func TestPreemptSelfRejected(t *testing.T) {
	g := newPrGuard(t, 4)
	registerHost(t, g, "lun-0", "host-a", 100)
	reserveHost(t, g, "lun-0", "host-a", 100, impl.ReservationWriteExclusive)

	if _, err := g.Preempt("lun-0", "host-a", 100); !errors.Is(err, impl.ErrAlreadyHolder) {
		t.Fatalf("self preempt error = %v, want ErrAlreadyHolder", err)
	}
	gen, err := g.Generation("lun-0")
	if err != nil || gen != 1 {
		t.Fatalf("generation after rejected preempt = %d err=%v, want 1", gen, err)
	}
	holder, err := g.Holder("lun-0")
	if err != nil || holder != "host-a" {
		t.Fatalf("holder after rejected preempt = %q err=%v, want host-a", holder, err)
	}
}

func TestCheckWriteRejectsStaleGeneration(t *testing.T) {
	g := newPrGuard(t, 4)
	registerHost(t, g, "lun-0", "host-a", 100)
	registerHost(t, g, "lun-0", "host-b", 200)
	reserveHost(t, g, "lun-0", "host-a", 100, impl.ReservationWriteExclusive)

	if err := g.CheckWrite("lun-0", "host-a", 100, 0); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("stale generation write error = %v, want ErrStaleGeneration", err)
	}
	if err := g.CheckWrite("lun-0", "host-a", 100, 1); err != nil {
		t.Fatalf("holder write rejected: %v", err)
	}
	if err := g.CheckWrite("lun-0", "host-b", 200, 1); !errors.Is(err, impl.ErrNotHolder) {
		t.Fatalf("non holder write error = %v, want ErrNotHolder", err)
	}
}

func TestUnregisterBlockedByActiveReservation(t *testing.T) {
	g := newPrGuard(t, 4)
	registerHost(t, g, "lun-0", "host-a", 100)
	reserveHost(t, g, "lun-0", "host-a", 100, impl.ReservationWriteExclusive)

	if err := g.Unregister("lun-0", "host-a", 100); !errors.Is(err, impl.ErrReservationActive) {
		t.Fatalf("unregister holder error = %v, want ErrReservationActive", err)
	}
	regs := g.Registrants("lun-0")
	if len(regs) != 1 || regs[0] != "host-a" {
		t.Fatalf("registrants after rejected unregister = %v, want [host-a]", regs)
	}
}

func TestCleanupHostReleasesReservationAcrossLUNs(t *testing.T) {
	g := newPrGuard(t, 4)
	registerHost(t, g, "lun-0", "host-a", 100)
	registerHost(t, g, "lun-1", "host-a", 100)
	registerHost(t, g, "lun-0", "host-b", 200)
	reserveHost(t, g, "lun-0", "host-a", 100, impl.ReservationWriteExclusive)

	if removed := g.CleanupHost("host-a"); removed != 2 {
		t.Fatalf("CleanupHost removed %d luns, want 2", removed)
	}
	if regs := g.Registrants("lun-0"); len(regs) != 1 || regs[0] != "host-b" {
		t.Fatalf("lun-0 registrants = %v, want [host-b]", regs)
	}
	if _, err := g.Holder("lun-0"); !errors.Is(err, impl.ErrNoReservation) {
		t.Fatalf("lun-0 holder after cleanup error = %v, want ErrNoReservation", err)
	}
	gen, err := g.Generation("lun-0")
	if err != nil {
		t.Fatalf("Generation after cleanup failed: %v", err)
	}
	if gen != 2 {
		t.Fatalf("lun-0 generation after cleanup = %d, want 2", gen)
	}
	if regs := g.Registrants("lun-1"); len(regs) != 0 {
		t.Fatalf("lun-1 registrants = %v, want none", regs)
	}
}
