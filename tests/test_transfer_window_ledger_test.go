package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-game-dev2-01"
)

var windowBase = time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)

func openDefaultWindow(t *testing.T, l *impl.TransferLedger) {
	t.Helper()
	if err := l.OpenWindow("S1", windowBase, windowBase.Add(72*time.Hour)); err != nil {
		t.Fatalf("OpenWindow(S1) failed: %v", err)
	}
}

func submitOffer(t *testing.T, l *impl.TransferLedger, club, player string, salary int64, at time.Time) impl.OfferID {
	t.Helper()
	id, err := l.Submit(club, player, impl.Terms{Salary: salary, Years: 2}, at)
	if err != nil {
		t.Fatalf("Submit(%s,%s) failed: %v", club, player, err)
	}
	return id
}

func approveOffer(t *testing.T, l *impl.TransferLedger, id impl.OfferID, at time.Time) {
	t.Helper()
	if err := l.Approve(string(id), "league-registrar", at); err != nil {
		t.Fatalf("Approve(%s) failed: %v", id, err)
	}
}

func registerOffer(t *testing.T, l *impl.TransferLedger, id impl.OfferID, at time.Time) {
	t.Helper()
	if err := l.Register(string(id), at); err != nil {
		t.Fatalf("Register(%s) failed: %v", id, err)
	}
}

func signPlayer(t *testing.T, l *impl.TransferLedger, club, player string, salary int64, at time.Time) impl.OfferID {
	t.Helper()
	id := submitOffer(t, l, club, player, salary, at)
	approveOffer(t, l, id, at)
	registerOffer(t, l, id, at)
	return id
}

func rosterOf(t *testing.T, l *impl.TransferLedger, club string) []impl.Contract {
	t.Helper()
	list, err := l.Roster(club)
	if err != nil {
		t.Fatalf("Roster(%s) failed: %v", club, err)
	}
	return list
}

func capOf(t *testing.T, l *impl.TransferLedger, club string) impl.CapState {
	t.Helper()
	state, err := l.Cap(club)
	if err != nil {
		t.Fatalf("Cap(%s) failed: %v", club, err)
	}
	return state
}

func TestOpenWindowValidatesRangeAndKeepsPreviousWindow(t *testing.T) {
	l := impl.NewTransferLedger(4, 1000)
	if err := l.OpenWindow("S1", windowBase, windowBase.Add(48*time.Hour)); err != nil {
		t.Fatalf("OpenWindow valid failed: %v", err)
	}
	if err := l.OpenWindow("", windowBase, windowBase.Add(time.Hour)); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("blank season error = %v, want ErrInvalidArgument", err)
	}
	if err := l.OpenWindow("S2", windowBase.Add(2*time.Hour), windowBase.Add(time.Hour)); !errors.Is(err, impl.ErrInvalidWindow) {
		t.Fatalf("inverted range error = %v, want ErrInvalidWindow", err)
	}
	window, err := l.Window()
	if err != nil {
		t.Fatalf("Window failed: %v", err)
	}
	if window.Season != "S1" || !window.Open {
		t.Fatalf("window after rejected opens = %+v, want season S1 open", window)
	}
	if !window.Start.Equal(windowBase) || !window.End.Equal(windowBase.Add(48*time.Hour)) {
		t.Fatalf("window bounds = %v/%v, want %v/%v", window.Start, window.End, windowBase, windowBase.Add(48*time.Hour))
	}
}

func TestSubmitRefusedOutsideWindow(t *testing.T) {
	l := impl.NewTransferLedger(4, 1000)
	if _, err := l.Submit("A", "p1", impl.Terms{Salary: 10}, windowBase); !errors.Is(err, impl.ErrWindowClosed) {
		t.Fatalf("submit before any window error = %v, want ErrWindowClosed", err)
	}
	openDefaultWindow(t, l)
	if _, err := l.Submit("A", "p1", impl.Terms{Salary: 10}, windowBase.Add(-time.Hour)); !errors.Is(err, impl.ErrWindowClosed) {
		t.Fatalf("submit before start error = %v, want ErrWindowClosed", err)
	}
	if _, err := l.Submit("A", "p1", impl.Terms{Salary: 10}, windowBase.Add(73*time.Hour)); !errors.Is(err, impl.ErrWindowClosed) {
		t.Fatalf("submit after end error = %v, want ErrWindowClosed", err)
	}
	if state := capOf(t, l, "A"); state.Roster != 0 || state.Salary != 0 {
		t.Fatalf("refused offers changed occupancy: %+v", state)
	}
	id := submitOffer(t, l, "A", "p1", 10, windowBase.Add(time.Hour))
	if id == "" {
		t.Fatalf("offer id is empty")
	}
}

func TestWithdrawOnlyBeforeRegistration(t *testing.T) {
	l := impl.NewTransferLedger(4, 1000)
	openDefaultWindow(t, l)
	id := submitOffer(t, l, "A", "p1", 100, windowBase)
	if err := l.Withdraw(string(id), windowBase); err != nil {
		t.Fatalf("first Withdraw failed: %v", err)
	}
	if err := l.Withdraw(string(id), windowBase); !errors.Is(err, impl.ErrNotWithdrawable) {
		t.Fatalf("second Withdraw error = %v, want ErrNotWithdrawable", err)
	}
	if err := l.Withdraw("missing", windowBase); !errors.Is(err, impl.ErrOfferNotFound) {
		t.Fatalf("unknown offer Withdraw error = %v, want ErrOfferNotFound", err)
	}
	if err := l.Register(string(id), windowBase); !errors.Is(err, impl.ErrNotApproved) {
		t.Fatalf("Register withdrawn offer error = %v, want ErrNotApproved", err)
	}
	if state := capOf(t, l, "A"); state.Roster != 0 || state.Salary != 0 {
		t.Fatalf("withdrawn offer changed occupancy: %+v", state)
	}
}

func TestApproveValidatesOfferState(t *testing.T) {
	l := impl.NewTransferLedger(4, 1000)
	openDefaultWindow(t, l)
	if err := l.Approve("missing", "registrar", windowBase); !errors.Is(err, impl.ErrOfferNotFound) {
		t.Fatalf("unknown offer Approve error = %v, want ErrOfferNotFound", err)
	}
	id := submitOffer(t, l, "A", "p1", 100, windowBase)
	if err := l.Approve(string(id), "  ", windowBase); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("blank approver error = %v, want ErrInvalidArgument", err)
	}
	if err := l.Approve(string(id), "registrar", windowBase); err != nil {
		t.Fatalf("first Approve failed: %v", err)
	}
	if err := l.Approve(string(id), "registrar", windowBase); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("second Approve error = %v, want ErrInvalidState", err)
	}
	withdrawn := submitOffer(t, l, "A", "p2", 100, windowBase)
	if err := l.Withdraw(string(withdrawn), windowBase); err != nil {
		t.Fatalf("Withdraw failed: %v", err)
	}
	if err := l.Approve(string(withdrawn), "registrar", windowBase); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("Approve withdrawn offer error = %v, want ErrInvalidState", err)
	}
}

func TestRegisterRequiresApprovedOffer(t *testing.T) {
	l := impl.NewTransferLedger(4, 1000)
	openDefaultWindow(t, l)
	if err := l.Register("missing", windowBase); !errors.Is(err, impl.ErrOfferNotFound) {
		t.Fatalf("unknown offer Register error = %v, want ErrOfferNotFound", err)
	}
	id := submitOffer(t, l, "A", "p1", 100, windowBase)
	if err := l.Register(string(id), windowBase); !errors.Is(err, impl.ErrNotApproved) {
		t.Fatalf("Register submitted offer error = %v, want ErrNotApproved", err)
	}
	approveOffer(t, l, id, windowBase)
	registerOffer(t, l, id, windowBase)
	if err := l.Register(string(id), windowBase); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("second Register error = %v, want ErrInvalidState", err)
	}
}

func TestRegisterUpdatesRosterAndCap(t *testing.T) {
	l := impl.NewTransferLedger(4, 1000)
	openDefaultWindow(t, l)
	signPlayer(t, l, "A", "zoe", 300, windowBase)
	signPlayer(t, l, "A", "amy", 200, windowBase)

	state := capOf(t, l, "A")
	if state.Roster != 2 || state.Salary != 500 {
		t.Fatalf("cap = %+v, want roster 2 salary 500", state)
	}
	if state.RosterLimit != 4 || state.SalaryLimit != 1000 {
		t.Fatalf("limits = %d/%d, want 4/1000", state.RosterLimit, state.SalaryLimit)
	}
	if state.RemainingSlots != 2 || state.RemainingSalary != 500 {
		t.Fatalf("remaining = %d/%d, want 2/500", state.RemainingSlots, state.RemainingSalary)
	}
	roster := rosterOf(t, l, "A")
	if len(roster) != 2 {
		t.Fatalf("roster length = %d, want 2", len(roster))
	}
	if roster[0].Player != "amy" || roster[1].Player != "zoe" {
		t.Fatalf("roster order = %s,%s, want amy,zoe", roster[0].Player, roster[1].Player)
	}
	for _, contract := range roster {
		if contract.Status != impl.ContractRegistered || contract.Club != "A" {
			t.Fatalf("contract = %+v, want registered at A", contract)
		}
	}
}

func TestRegisterRejectsSecondActiveContractForPlayer(t *testing.T) {
	l := impl.NewTransferLedger(8, 5000)
	openDefaultWindow(t, l)
	first := submitOffer(t, l, "A", "shared", 400, windowBase)
	approveOffer(t, l, first, windowBase)
	second := submitOffer(t, l, "B", "shared", 400, windowBase)
	approveOffer(t, l, second, windowBase)

	registerOffer(t, l, first, windowBase)
	if err := l.Register(string(second), windowBase); !errors.Is(err, impl.ErrDuplicatePlayer) {
		t.Fatalf("second registration error = %v, want ErrDuplicatePlayer", err)
	}
	if state := capOf(t, l, "A"); state.Roster != 1 || state.Salary != 400 {
		t.Fatalf("club A cap = %+v, want roster 1 salary 400", state)
	}
	if state := capOf(t, l, "B"); state.Roster != 0 || state.Salary != 0 {
		t.Fatalf("club B cap = %+v, want empty", state)
	}
	if roster := rosterOf(t, l, "B"); len(roster) != 0 {
		t.Fatalf("club B roster length = %d, want 0", len(roster))
	}
}

func TestRegisterRejectsWholeOfferWhenRosterFull(t *testing.T) {
	l := impl.NewTransferLedger(1, 5000)
	openDefaultWindow(t, l)
	signPlayer(t, l, "A", "p1", 100, windowBase)
	id := submitOffer(t, l, "A", "p2", 100, windowBase)
	approveOffer(t, l, id, windowBase)
	if err := l.Register(string(id), windowBase); !errors.Is(err, impl.ErrRosterFull) {
		t.Fatalf("roster full error = %v, want ErrRosterFull", err)
	}
	state := capOf(t, l, "A")
	if state.Roster != 1 || state.Salary != 100 {
		t.Fatalf("cap after rejected registration = %+v, want roster 1 salary 100", state)
	}
	if roster := rosterOf(t, l, "A"); len(roster) != 1 {
		t.Fatalf("roster length = %d, want 1", len(roster))
	}
}

func TestRegisterRejectsWholeOfferWhenSalaryCapExceeded(t *testing.T) {
	l := impl.NewTransferLedger(5, 1000)
	openDefaultWindow(t, l)
	signPlayer(t, l, "A", "p1", 600, windowBase)
	id := submitOffer(t, l, "A", "p2", 500, windowBase)
	approveOffer(t, l, id, windowBase)
	if err := l.Register(string(id), windowBase); !errors.Is(err, impl.ErrSalaryCapExceeded) {
		t.Fatalf("salary cap error = %v, want ErrSalaryCapExceeded", err)
	}
	state := capOf(t, l, "A")
	if state.Roster != 1 || state.Salary != 600 {
		t.Fatalf("cap after rejected registration = %+v, want roster 1 salary 600", state)
	}
}

func TestReleaseFreesRosterAndSalary(t *testing.T) {
	l := impl.NewTransferLedger(4, 2000)
	openDefaultWindow(t, l)
	signPlayer(t, l, "A", "p1", 600, windowBase)
	roster := rosterOf(t, l, "A")
	if len(roster) != 1 {
		t.Fatalf("roster length = %d, want 1", len(roster))
	}
	contractID := roster[0].ID
	if err := l.Release(string(contractID), windowBase.Add(time.Hour)); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	state := capOf(t, l, "A")
	if state.Roster != 0 || state.Salary != 0 || state.RemainingSlots != 4 {
		t.Fatalf("cap after release = %+v, want empty roster", state)
	}
	if roster := rosterOf(t, l, "A"); len(roster) != 0 {
		t.Fatalf("roster after release length = %d, want 0", len(roster))
	}
	if err := l.Release(string(contractID), windowBase.Add(2*time.Hour)); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("second Release error = %v, want ErrInvalidState", err)
	}
	if err := l.Release("missing", windowBase); !errors.Is(err, impl.ErrContractNotFound) {
		t.Fatalf("unknown Release error = %v, want ErrContractNotFound", err)
	}
}

func TestLoanMarksRegisteredContract(t *testing.T) {
	l := impl.NewTransferLedger(4, 2000)
	openDefaultWindow(t, l)
	offer := signPlayer(t, l, "A", "p1", 400, windowBase)
	until := windowBase.Add(30 * 24 * time.Hour)
	if err := l.Loan(string(offer), "B", until); err != nil {
		t.Fatalf("Loan failed: %v", err)
	}
	roster := rosterOf(t, l, "A")
	if len(roster) != 1 {
		t.Fatalf("roster length = %d, want 1", len(roster))
	}
	contract := roster[0]
	if contract.Status != impl.ContractLoaned || contract.LoanTo != "B" {
		t.Fatalf("loaned contract = %+v, want loaned to B", contract)
	}
	if !contract.LoanUntil.Equal(until) {
		t.Fatalf("loan until = %v, want %v", contract.LoanUntil, until)
	}
	if contract.LoanID == "" {
		t.Fatalf("loan id is empty")
	}
	unregistered := submitOffer(t, l, "A", "p2", 100, windowBase)
	approveOffer(t, l, unregistered, windowBase)
	if err := l.Loan(string(unregistered), "B", until); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("Loan unregistered offer error = %v, want ErrInvalidState", err)
	}
}

func TestApproveAndRegisterStillAllowedAfterWindowClose(t *testing.T) {
	l := impl.NewTransferLedger(4, 1000)
	if err := l.OpenWindow("S1", windowBase, windowBase.Add(time.Hour)); err != nil {
		t.Fatalf("OpenWindow failed: %v", err)
	}
	id := submitOffer(t, l, "A", "p1", 100, windowBase.Add(30*time.Minute))
	closedAt := windowBase.Add(2 * time.Hour)
	if err := l.Approve(string(id), "registrar", closedAt); err != nil {
		t.Fatalf("Approve after close failed: %v", err)
	}
	if err := l.Register(string(id), closedAt.Add(time.Hour)); err != nil {
		t.Fatalf("Register after close failed: %v", err)
	}
	if _, err := l.Submit("A", "p2", impl.Terms{Salary: 10}, closedAt); !errors.Is(err, impl.ErrWindowClosed) {
		t.Fatalf("new Submit after close error = %v, want ErrWindowClosed", err)
	}
	if state := capOf(t, l, "A"); state.Roster != 1 || state.Salary != 100 {
		t.Fatalf("cap = %+v, want roster 1 salary 100", state)
	}
}

func TestConcurrentRegisterSamePlayerOnlyOneWins(t *testing.T) {
	l := impl.NewTransferLedger(8, 5000)
	openDefaultWindow(t, l)
	first := submitOffer(t, l, "A", "shared", 300, windowBase)
	approveOffer(t, l, first, windowBase)
	second := submitOffer(t, l, "B", "shared", 300, windowBase)
	approveOffer(t, l, second, windowBase)

	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		errs[0] = l.Register(string(first), windowBase.Add(time.Minute))
	}()
	go func() {
		defer wg.Done()
		errs[1] = l.Register(string(second), windowBase.Add(time.Minute))
	}()
	wg.Wait()

	success := 0
	for _, err := range errs {
		switch {
		case err == nil:
			success++
		case errors.Is(err, impl.ErrDuplicatePlayer):
		default:
			t.Fatalf("concurrent Register returned unexpected error: %v", err)
		}
	}
	if success != 1 {
		t.Fatalf("successful registrations = %d, want exactly 1", success)
	}
	total := len(rosterOf(t, l, "A")) + len(rosterOf(t, l, "B"))
	if total != 1 {
		t.Fatalf("active contracts across clubs = %d, want 1", total)
	}
}

func TestSnapshotRestoreKeepsWindowAndOccupancy(t *testing.T) {
	l := impl.NewTransferLedger(2, 1000)
	openDefaultWindow(t, l)
	signPlayer(t, l, "A", "p1", 400, windowBase)
	payload, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	other := impl.NewTransferLedger(9, 9000)
	if err := other.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	state := capOf(t, other, "A")
	if state.RosterLimit != 2 || state.SalaryLimit != 1000 {
		t.Fatalf("restored limits = %d/%d, want 2/1000", state.RosterLimit, state.SalaryLimit)
	}
	if state.Roster != 1 || state.Salary != 400 {
		t.Fatalf("restored occupancy = roster %d salary %d, want 1/400", state.Roster, state.Salary)
	}
	window, err := other.Window()
	if err != nil {
		t.Fatalf("Window failed: %v", err)
	}
	if window.Season != "S1" || !window.Open {
		t.Fatalf("restored window = %+v, want S1 open", window)
	}
	if roster := rosterOf(t, other, "A"); len(roster) != 1 || roster[0].Player != "p1" {
		t.Fatalf("restored roster = %+v, want one contract for p1", roster)
	}
}

func TestRestoreRejectsCorruptPayloadAndKeepsLedger(t *testing.T) {
	l := impl.NewTransferLedger(2, 1000)
	openDefaultWindow(t, l)
	signPlayer(t, l, "A", "p1", 400, windowBase)
	if err := l.Restore([]byte("this is not a transfer snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt Restore error = %v, want ErrBadSnapshot", err)
	}
	state := capOf(t, l, "A")
	if state.Roster != 1 || state.Salary != 400 {
		t.Fatalf("cap after failed restore = %+v, want roster 1 salary 400", state)
	}
}
