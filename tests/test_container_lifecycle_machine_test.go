package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-sys-virt2-01"
)

type fakeRuntime struct {
	mu       sync.Mutex
	spawns   map[string]int
	signals  []string
	spawnErr error
	graceErr error
	alive    map[string]bool
}

func (f *fakeRuntime) Spawn(id string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.spawnErr != nil {
		return "", f.spawnErr
	}
	if f.spawns == nil {
		f.spawns = map[string]int{}
	}
	f.spawns[id]++
	return "h-" + id, nil
}

func (f *fakeRuntime) Signal(handle string, force bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !force && f.graceErr != nil {
		return f.graceErr
	}
	if force {
		f.signals = append(f.signals, "force:"+handle)
	} else {
		f.signals = append(f.signals, "grace:"+handle)
	}
	return nil
}

func (f *fakeRuntime) Probe(handle string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.alive == nil {
		return true, nil
	}
	return f.alive[handle], nil
}

func (f *fakeRuntime) spawnCount(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.spawns[id]
}

func (f *fakeRuntime) signalLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.signals))
	copy(out, f.signals)
	return out
}

func newMachine(opts impl.MachineOptions) (*impl.ContainerLifecycleMachine, *fakeRuntime) {
	rt := &fakeRuntime{spawns: map[string]int{}, alive: map[string]bool{}}
	return impl.NewContainerLifecycleMachine(opts, rt), rt
}

func mustCreate(t *testing.T, m *impl.ContainerLifecycleMachine, id, image string) impl.ContainerRecord {
	t.Helper()
	rec, err := m.Create(id, image)
	if err != nil {
		t.Fatalf("Create(%s, %s) failed: %v", id, image, err)
	}
	return rec
}

func TestCreateRecordsInitialState(t *testing.T) {
	m, _ := newMachine(impl.MachineOptions{MaxContainers: 4, MaxGenerationSpan: 3})

	rec := mustCreate(t, m, "c1", "img-a")
	if rec.State != impl.StateCreated || rec.Generation != 1 || rec.HandleID != "" {
		t.Fatalf("record = %+v, want created generation 1 without handle", rec)
	}
	list := m.List()
	if len(list) != 1 || list[0].ID != "c1" {
		t.Fatalf("List() = %+v, want exactly c1", list)
	}
	st, err := m.Status("c1")
	if err != nil {
		t.Fatalf("Status(c1) failed: %v", err)
	}
	if st.State != impl.StateCreated {
		t.Fatalf("Status(c1).State = %s, want created", st.State)
	}
}

func TestCreateRejectsBlankInput(t *testing.T) {
	m, _ := newMachine(impl.MachineOptions{MaxContainers: 4, MaxGenerationSpan: 3})

	if _, err := m.Create(" ", "img-a"); !errors.Is(err, impl.ErrInvalidID) {
		t.Fatalf("blank id error = %v, want ErrInvalidID", err)
	}
	if _, err := m.Create("c1", "  "); !errors.Is(err, impl.ErrInvalidImage) {
		t.Fatalf("blank image error = %v, want ErrInvalidImage", err)
	}
	if got := len(m.List()); got != 0 {
		t.Fatalf("List length = %d, want 0 after rejected creates", got)
	}
}

func TestCreateRejectsDuplicateID(t *testing.T) {
	m, _ := newMachine(impl.MachineOptions{MaxContainers: 4, MaxGenerationSpan: 3})

	mustCreate(t, m, "c1", "img-a")
	if _, err := m.Create("c1", "img-b"); !errors.Is(err, impl.ErrContainerExists) {
		t.Fatalf("duplicate create error = %v, want ErrContainerExists", err)
	}
	if got := len(m.List()); got != 1 {
		t.Fatalf("List length = %d, want 1", got)
	}
}

func TestCreateEnforcesContainerLimit(t *testing.T) {
	m, _ := newMachine(impl.MachineOptions{MaxContainers: 2, MaxGenerationSpan: 3})

	mustCreate(t, m, "c1", "img-a")
	mustCreate(t, m, "c2", "img-a")
	if _, err := m.Create("c3", "img-a"); !errors.Is(err, impl.ErrContainerLimit) {
		t.Fatalf("third create error = %v, want ErrContainerLimit", err)
	}
	if got := len(m.List()); got != 2 {
		t.Fatalf("List length = %d, want 2", got)
	}
}

func TestStartRunsCreatedContainer(t *testing.T) {
	m, rt := newMachine(impl.MachineOptions{MaxContainers: 4, MaxGenerationSpan: 3})

	mustCreate(t, m, "c1", "img-a")
	rec, err := m.Start("c1")
	if err != nil {
		t.Fatalf("Start(c1) failed: %v", err)
	}
	if rec.State != impl.StateRunning || rec.Generation != 1 || rec.HandleID != "h-c1" {
		t.Fatalf("record after start = %+v", rec)
	}
	if n := rt.spawnCount("c1"); n != 1 {
		t.Fatalf("spawn count = %d, want 1", n)
	}
}

func TestStartIsIdempotentWhileRunning(t *testing.T) {
	m, rt := newMachine(impl.MachineOptions{MaxContainers: 4, MaxGenerationSpan: 3})

	mustCreate(t, m, "c1", "img-a")
	first, err := m.Start("c1")
	if err != nil {
		t.Fatalf("first Start failed: %v", err)
	}
	second, err := m.Start("c1")
	if err != nil {
		t.Fatalf("second Start failed: %v", err)
	}
	if second.Generation != first.Generation || second.State != impl.StateRunning {
		t.Fatalf("second start = %+v, want same running generation %d", second, first.Generation)
	}
	if n := rt.spawnCount("c1"); n != 1 {
		t.Fatalf("spawn count = %d, want 1", n)
	}
}

func TestStartAfterStopAdvancesGeneration(t *testing.T) {
	m, rt := newMachine(impl.MachineOptions{MaxContainers: 4, MaxGenerationSpan: 4})

	mustCreate(t, m, "c1", "img-a")
	if _, err := m.Start("c1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if _, err := m.Stop("c1"); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	rec, err := m.Start("c1")
	if err != nil {
		t.Fatalf("restart failed: %v", err)
	}
	if rec.State != impl.StateRunning || rec.Generation != 2 {
		t.Fatalf("restart record = %+v, want running generation 2", rec)
	}
	if n := rt.spawnCount("c1"); n != 2 {
		t.Fatalf("spawn count = %d, want 2", n)
	}
}

func TestStartEnforcesGenerationSpan(t *testing.T) {
	m, _ := newMachine(impl.MachineOptions{MaxContainers: 4, MaxGenerationSpan: 2})

	mustCreate(t, m, "c1", "img-a")
	if _, err := m.Start("c1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if _, err := m.Stop("c1"); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if _, err := m.Start("c1"); err != nil {
		t.Fatalf("second generation start failed: %v", err)
	}
	if _, err := m.Stop("c1"); err != nil {
		t.Fatalf("second Stop failed: %v", err)
	}
	if _, err := m.Start("c1"); !errors.Is(err, impl.ErrGenerationLimit) {
		t.Fatalf("third generation error = %v, want ErrGenerationLimit", err)
	}
	st, err := m.Status("c1")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if st.State != impl.StateStopped || st.Generation != 2 {
		t.Fatalf("state after rejected start = %+v, want stopped generation 2", st)
	}
}

func TestStopRunningIsGraceful(t *testing.T) {
	m, rt := newMachine(impl.MachineOptions{MaxContainers: 4, MaxGenerationSpan: 3})

	mustCreate(t, m, "c1", "img-a")
	if _, err := m.Start("c1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	res, err := m.Stop("c1")
	if err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if res.State != impl.StateStopped || !res.Graceful || res.Forced {
		t.Fatalf("stop result = %+v, want stopped graceful without force", res)
	}
	log := rt.signalLog()
	if len(log) != 1 || log[0] != "grace:h-c1" {
		t.Fatalf("signal log = %v, want one graceful signal", log)
	}
}

func TestStopUsesForceAfterGracefulFailure(t *testing.T) {
	m, rt := newMachine(impl.MachineOptions{MaxContainers: 4, MaxGenerationSpan: 3})
	rt.graceErr = errors.New("graceful signal refused")

	mustCreate(t, m, "c1", "img-a")
	if _, err := m.Start("c1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	res, err := m.Stop("c1")
	if err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if res.State != impl.StateStopped || res.Graceful || !res.Forced {
		t.Fatalf("stop result = %+v, want stopped forced", res)
	}
	log := rt.signalLog()
	if len(log) != 1 || log[0] != "force:h-c1" {
		t.Fatalf("signal log = %v, want one forced signal", log)
	}
}

func TestStopRejectsCreatedContainer(t *testing.T) {
	m, _ := newMachine(impl.MachineOptions{MaxContainers: 4, MaxGenerationSpan: 3})

	mustCreate(t, m, "c1", "img-a")
	if _, err := m.Stop("c1"); !errors.Is(err, impl.ErrNotRunning) {
		t.Fatalf("stop created error = %v, want ErrNotRunning", err)
	}
	st, err := m.Status("c1")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if st.State != impl.StateCreated {
		t.Fatalf("state = %s, want created", st.State)
	}
}

func TestDeleteRemovesContainer(t *testing.T) {
	m, _ := newMachine(impl.MachineOptions{MaxContainers: 4, MaxGenerationSpan: 3})

	mustCreate(t, m, "c1", "img-a")
	if _, err := m.Start("c1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if _, err := m.Stop("c1"); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	res, err := m.Delete("c1")
	if err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if res.ID != "c1" || res.Generation != 1 {
		t.Fatalf("delete result = %+v", res)
	}
	if got := len(m.List()); got != 0 {
		t.Fatalf("List length = %d, want 0", got)
	}
	if _, err := m.Status("c1"); !errors.Is(err, impl.ErrDeleted) {
		t.Fatalf("status after delete error = %v, want ErrDeleted", err)
	}
}

func TestDeleteRejectsRunningContainer(t *testing.T) {
	m, _ := newMachine(impl.MachineOptions{MaxContainers: 4, MaxGenerationSpan: 3})

	mustCreate(t, m, "c1", "img-a")
	if _, err := m.Start("c1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if _, err := m.Delete("c1"); !errors.Is(err, impl.ErrStillRunning) {
		t.Fatalf("delete running error = %v, want ErrStillRunning", err)
	}
	st, err := m.Status("c1")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if st.State != impl.StateRunning {
		t.Fatalf("state = %s, want running", st.State)
	}
}

func TestSnapshotRestoreKeepsStates(t *testing.T) {
	m, _ := newMachine(impl.MachineOptions{MaxContainers: 4, MaxGenerationSpan: 3})

	mustCreate(t, m, "c1", "img-a")
	if _, err := m.Start("c1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	mustCreate(t, m, "c2", "img-b")

	data, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored, rt := newMachine(impl.MachineOptions{MaxContainers: 9, MaxGenerationSpan: 9})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	rec, err := restored.Status("c1")
	if err != nil {
		t.Fatalf("Status(c1) after restore failed: %v", err)
	}
	if rec.State != impl.StateRunning || rec.Generation != 1 || rec.HandleID != "h-c1" {
		t.Fatalf("restored c1 = %+v, want running generation 1 with handle", rec)
	}
	rec2, err := restored.Status("c2")
	if err != nil {
		t.Fatalf("Status(c2) after restore failed: %v", err)
	}
	if rec2.State != impl.StateCreated {
		t.Fatalf("restored c2 = %+v, want created", rec2)
	}
	if n := rt.spawnCount("c1"); n != 0 {
		t.Fatalf("restore spawned %d processes, want 0", n)
	}
	if got := len(restored.List()); got != 2 {
		t.Fatalf("restored List length = %d, want 2", got)
	}
}

func TestRestoreRejectsBadPayload(t *testing.T) {
	m, _ := newMachine(impl.MachineOptions{MaxContainers: 4, MaxGenerationSpan: 3})

	mustCreate(t, m, "c1", "img-a")
	if err := m.Restore([]byte("{not a snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad payload error = %v, want ErrBadSnapshot", err)
	}
	st, err := m.Status("c1")
	if err != nil {
		t.Fatalf("Status after rejected restore failed: %v", err)
	}
	if st.ID != "c1" {
		t.Fatalf("state damaged by rejected restore: %+v", st)
	}
}
