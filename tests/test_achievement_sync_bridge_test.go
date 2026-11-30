package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-game-other2-03"
)

var bridgeBase = time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)

func newBridge(cfg impl.BridgeConfig) *impl.AchievementSyncBridge {
	b := impl.NewAchievementSyncBridge(cfg)
	b.SetNow(bridgeBase)
	return b
}

func mustRegisterAchievement(t *testing.T, b *impl.AchievementSyncBridge, id, title string, points int) {
	t.Helper()
	if err := b.RegisterAchievement(impl.Achievement{ID: id, Title: title, Points: points}); err != nil {
		t.Fatalf("RegisterAchievement(%s) failed: %v", id, err)
	}
}

func mustLink(t *testing.T, b *impl.AchievementSyncBridge, platform string, mapping map[string]string) {
	t.Helper()
	if err := b.LinkPlatform(platform, impl.PlatformConfig{Mapping: mapping}); err != nil {
		t.Fatalf("LinkPlatform(%s) failed: %v", platform, err)
	}
}

func mustUnlock(t *testing.T, b *impl.AchievementSyncBridge, player, achievement string) []impl.SyncResult {
	t.Helper()
	res, err := b.Unlock(player, achievement)
	if err != nil {
		t.Fatalf("Unlock(%s,%s) failed: %v", player, achievement, err)
	}
	return res
}

func mustStatus(t *testing.T, b *impl.AchievementSyncBridge, player, achievement string) impl.UnlockState {
	t.Helper()
	st, err := b.Status(player, achievement)
	if err != nil {
		t.Fatalf("Status(%s,%s) failed: %v", player, achievement, err)
	}
	return st
}

func TestRegisterAchievementTrimsAndRejectsDuplicates(t *testing.T) {
	b := newBridge(impl.BridgeConfig{})

	if err := b.RegisterAchievement(impl.Achievement{ID: " ", Title: "首胜", Points: 1}); !errors.Is(err, impl.ErrInvalidAchievement) {
		t.Fatalf("blank id error = %v, want ErrInvalidAchievement", err)
	}
	if err := b.RegisterAchievement(impl.Achievement{ID: "first_win", Title: "  ", Points: 1}); !errors.Is(err, impl.ErrInvalidAchievement) {
		t.Fatalf("blank title error = %v, want ErrInvalidAchievement", err)
	}
	if err := b.RegisterAchievement(impl.Achievement{ID: "first_win", Title: "首胜", Points: -1}); !errors.Is(err, impl.ErrInvalidAchievement) {
		t.Fatalf("negative points error = %v, want ErrInvalidAchievement", err)
	}
	if err := b.RegisterAchievement(impl.Achievement{ID: "  first_win  ", Title: " 首胜 ", Points: 10}); err != nil {
		t.Fatalf("RegisterAchievement failed: %v", err)
	}
	got, ok := b.Achievement("first_win")
	if !ok {
		t.Fatal("achievement first_win missing after registration")
	}
	if got.ID != "first_win" || got.Title != "首胜" || got.Points != 10 {
		t.Fatalf("stored achievement = %+v, want trimmed id and title with 10 points", got)
	}
	if err := b.RegisterAchievement(impl.Achievement{ID: "first_win", Title: "别的", Points: 5}); !errors.Is(err, impl.ErrAchievementExists) {
		t.Fatalf("duplicate error = %v, want ErrAchievementExists", err)
	}
	got, _ = b.Achievement("first_win")
	if got.Title != "首胜" || got.Points != 10 {
		t.Fatalf("duplicate registration modified record: %+v", got)
	}
}

func TestRegisterAchievementLimitRejectsWithoutPartialWrite(t *testing.T) {
	b := newBridge(impl.BridgeConfig{MaxAchievements: 2})

	mustRegisterAchievement(t, b, "first_win", "首胜", 10)
	mustRegisterAchievement(t, b, "speed_run", "极速通关", 20)
	if err := b.RegisterAchievement(impl.Achievement{ID: "no_death", Title: "无伤", Points: 30}); !errors.Is(err, impl.ErrAchievementLimit) {
		t.Fatalf("over limit error = %v, want ErrAchievementLimit", err)
	}
	if _, ok := b.Achievement("no_death"); ok {
		t.Fatal("rejected achievement was stored anyway")
	}
}

func TestLinkPlatformIdempotentAndMappingConflict(t *testing.T) {
	b := newBridge(impl.BridgeConfig{})

	if err := b.LinkPlatform("  ", impl.PlatformConfig{Mapping: map[string]string{"first_win": "psn-win"}}); !errors.Is(err, impl.ErrInvalidPlatform) {
		t.Fatalf("blank platform error = %v, want ErrInvalidPlatform", err)
	}
	if err := b.LinkPlatform("psn", impl.PlatformConfig{Mapping: map[string]string{"first_win": " "}}); !errors.Is(err, impl.ErrInvalidPlatform) {
		t.Fatalf("blank trophy id error = %v, want ErrInvalidPlatform", err)
	}

	mustLink(t, b, " psn ", map[string]string{"first_win": "psn-win"})
	if got := b.Platforms(); len(got) != 1 || got[0] != "psn" {
		t.Fatalf("Platforms() = %v, want [psn]", got)
	}
	if err := b.LinkPlatform("psn", impl.PlatformConfig{Mapping: map[string]string{"first_win": "psn-win"}}); err != nil {
		t.Fatalf("idempotent LinkPlatform failed: %v", err)
	}
	if err := b.LinkPlatform("psn", impl.PlatformConfig{Mapping: map[string]string{"first_win": "psn-other"}}); !errors.Is(err, impl.ErrPlatformConflict) {
		t.Fatalf("mapping conflict error = %v, want ErrPlatformConflict", err)
	}
	if got := b.Platforms(); len(got) != 1 {
		t.Fatalf("Platforms() after conflict = %v, want one entry", got)
	}
}

func TestLinkPlatformLimitAndInvalidConfig(t *testing.T) {
	b := newBridge(impl.BridgeConfig{MaxPlatforms: 1})

	mustLink(t, b, "psn", map[string]string{"first_win": "psn-win"})
	if err := b.LinkPlatform("xbox", impl.PlatformConfig{Mapping: map[string]string{"first_win": "xbox-win"}}); !errors.Is(err, impl.ErrPlatformLimit) {
		t.Fatalf("second platform error = %v, want ErrPlatformLimit", err)
	}
	if got := b.Platforms(); len(got) != 1 || got[0] != "psn" {
		t.Fatalf("Platforms() = %v, want [psn]", got)
	}
}

func TestUnlockRequiresKnownPlayerAndAchievement(t *testing.T) {
	b := newBridge(impl.BridgeConfig{})
	mustRegisterAchievement(t, b, "first_win", "首胜", 10)

	if _, err := b.Unlock("  ", "first_win"); !errors.Is(err, impl.ErrInvalidPlayer) {
		t.Fatalf("blank player error = %v, want ErrInvalidPlayer", err)
	}
	if _, err := b.Unlock("player-1", "  "); !errors.Is(err, impl.ErrUnknownAchievement) {
		t.Fatalf("blank achievement error = %v, want ErrUnknownAchievement", err)
	}
	if _, err := b.Unlock("player-1", "no_such_achievement"); !errors.Is(err, impl.ErrUnknownAchievement) {
		t.Fatalf("unknown achievement error = %v, want ErrUnknownAchievement", err)
	}
}

func TestUnlockCreatesTaskPerLinkedPlatform(t *testing.T) {
	b := newBridge(impl.BridgeConfig{})
	mustRegisterAchievement(t, b, "first_win", "首胜", 10)
	mustLink(t, b, "psn", map[string]string{"first_win": "psn-win"})
	mustLink(t, b, "xbox", map[string]string{"first_win": "xbox-win"})

	res := mustUnlock(t, b, "player-1", "first_win")
	if len(res) != 2 {
		t.Fatalf("unlock results = %d, want 2", len(res))
	}
	if res[0].Platform != "psn" || res[1].Platform != "xbox" {
		t.Fatalf("result platforms = %s,%s, want psn,xbox", res[0].Platform, res[1].Platform)
	}
	if res[0].TrophyID != "psn-win" || res[1].TrophyID != "xbox-win" {
		t.Fatalf("trophy ids = %s,%s", res[0].TrophyID, res[1].TrophyID)
	}
	if res[0].State != impl.TaskPending || res[1].State != impl.TaskPending {
		t.Fatalf("result states = %s,%s, want pending", res[0].State, res[1].State)
	}

	psnTasks, err := b.Pending("psn")
	if err != nil {
		t.Fatalf("Pending(psn) failed: %v", err)
	}
	if len(psnTasks) != 1 {
		t.Fatalf("pending psn tasks = %d, want 1", len(psnTasks))
	}
	if psnTasks[0].ID != res[0].TaskID || psnTasks[0].PlayerID != "player-1" || psnTasks[0].AchievementID != "first_win" {
		t.Fatalf("pending psn task = %+v", psnTasks[0])
	}
	if psnTasks[0].Attempts != 0 || !psnTasks[0].NextAttempt.IsZero() {
		t.Fatalf("fresh task attempts = %d next = %v, want 0 and zero time", psnTasks[0].Attempts, psnTasks[0].NextAttempt)
	}
	if _, err := b.Pending("pc"); !errors.Is(err, impl.ErrUnknownPlatform) {
		t.Fatalf("unknown platform error = %v, want ErrUnknownPlatform", err)
	}

	st := mustStatus(t, b, "player-1", "first_win")
	if len(st.Tasks) != 2 {
		t.Fatalf("status tasks = %d, want 2", len(st.Tasks))
	}
	if !st.UnlockedAt.Equal(bridgeBase) || st.Revoked {
		t.Fatalf("status = %+v, want unlock time %v and not revoked", st, bridgeBase)
	}
}

func TestUnlockDuplicateIsIdempotent(t *testing.T) {
	b := newBridge(impl.BridgeConfig{})
	mustRegisterAchievement(t, b, "first_win", "首胜", 10)
	mustLink(t, b, "psn", map[string]string{"first_win": "psn-win"})

	first := mustUnlock(t, b, "player-1", "first_win")
	b.SetNow(bridgeBase.Add(time.Hour))
	second := mustUnlock(t, b, "player-1", "first_win")

	if len(second) != 1 || second[0].TaskID != first[0].TaskID {
		t.Fatalf("duplicate unlock returned %+v, want task %s", second, first[0].TaskID)
	}
	tasks, err := b.Pending("psn")
	if err != nil {
		t.Fatalf("Pending failed: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("pending tasks = %d, want 1", len(tasks))
	}
	if tasks[0].Attempts != 0 {
		t.Fatalf("duplicate unlock changed attempts to %d", tasks[0].Attempts)
	}
	st := mustStatus(t, b, "player-1", "first_win")
	if !st.UnlockedAt.Equal(bridgeBase) {
		t.Fatalf("unlock time = %v, want original %v", st.UnlockedAt, bridgeBase)
	}
}

func TestUnlockRejectsWhenPendingQueueFull(t *testing.T) {
	b := newBridge(impl.BridgeConfig{MaxPendingPerPlatform: 1})
	mustRegisterAchievement(t, b, "first_win", "首胜", 10)
	mustRegisterAchievement(t, b, "speed_run", "极速通关", 20)
	mustLink(t, b, "psn", map[string]string{"first_win": "psn-win", "speed_run": "psn-speed"})

	mustUnlock(t, b, "player-1", "first_win")
	if _, err := b.Unlock("player-2", "speed_run"); !errors.Is(err, impl.ErrTaskLimit) {
		t.Fatalf("queue full error = %v, want ErrTaskLimit", err)
	}
	if _, err := b.Status("player-2", "speed_run"); !errors.Is(err, impl.ErrNotUnlocked) {
		t.Fatalf("rejected unlock left a record, status error = %v", err)
	}
	tasks, err := b.Pending("psn")
	if err != nil {
		t.Fatalf("Pending failed: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("pending tasks = %d, want 1", len(tasks))
	}
}

func TestApplyReceiptMarksSyncedAndDeduplicates(t *testing.T) {
	b := newBridge(impl.BridgeConfig{})
	mustRegisterAchievement(t, b, "first_win", "首胜", 10)
	mustLink(t, b, "psn", map[string]string{"first_win": "psn-win"})
	mustUnlock(t, b, "player-1", "first_win")

	if err := b.ApplyReceipt("psn", "rc-1", impl.ReceiptAccepted); err != nil {
		t.Fatalf("ApplyReceipt failed: %v", err)
	}
	st := mustStatus(t, b, "player-1", "first_win")
	if len(st.Tasks) != 1 || st.Tasks[0].State != impl.TaskSynced || st.Tasks[0].Attempts != 1 {
		t.Fatalf("task after accepted receipt = %+v", st.Tasks)
	}
	if tasks, err := b.Pending("psn"); err != nil || len(tasks) != 0 {
		t.Fatalf("Pending after accepted = %v, %v; want empty", tasks, err)
	}

	if err := b.ApplyReceipt("psn", "rc-1", impl.ReceiptAccepted); err != nil {
		t.Fatalf("duplicate receipt failed: %v", err)
	}
	st = mustStatus(t, b, "player-1", "first_win")
	if st.Tasks[0].Attempts != 1 || st.Tasks[0].State != impl.TaskSynced {
		t.Fatalf("duplicate receipt changed task: %+v", st.Tasks[0])
	}

	if err := b.ApplyReceipt("psn", "rc-2", impl.ReceiptAccepted); !errors.Is(err, impl.ErrNoPendingTask) {
		t.Fatalf("receipt without pending task error = %v, want ErrNoPendingTask", err)
	}
}

func TestApplyReceiptRejectedSchedulesRetry(t *testing.T) {
	b := newBridge(impl.BridgeConfig{RetryDelay: 90 * time.Second})
	mustRegisterAchievement(t, b, "first_win", "首胜", 10)
	mustLink(t, b, "psn", map[string]string{"first_win": "psn-win"})
	mustUnlock(t, b, "player-1", "first_win")

	if err := b.ApplyReceipt("psn", "rc-1", impl.ReceiptRejected); err != nil {
		t.Fatalf("ApplyReceipt(rejected) failed: %v", err)
	}
	st := mustStatus(t, b, "player-1", "first_win")
	if st.Tasks[0].State != impl.TaskPending || st.Tasks[0].Attempts != 1 {
		t.Fatalf("task after rejected = %+v", st.Tasks[0])
	}
	if want := bridgeBase.Add(90 * time.Second); !st.Tasks[0].NextAttempt.Equal(want) {
		t.Fatalf("next attempt = %v, want %v", st.Tasks[0].NextAttempt, want)
	}

	later := bridgeBase.Add(time.Minute)
	b.SetNow(later)
	if err := b.ApplyReceipt("psn", "rc-2", impl.ReceiptRejected); err != nil {
		t.Fatalf("second rejected receipt failed: %v", err)
	}
	st = mustStatus(t, b, "player-1", "first_win")
	if st.Tasks[0].Attempts != 2 {
		t.Fatalf("attempts = %d, want 2", st.Tasks[0].Attempts)
	}
	if want := later.Add(90 * time.Second); !st.Tasks[0].NextAttempt.Equal(want) {
		t.Fatalf("next attempt = %v, want %v", st.Tasks[0].NextAttempt, want)
	}
	if tasks, err := b.Pending("psn"); err != nil || len(tasks) != 1 {
		t.Fatalf("rejected task left pending queue: %v, %v", tasks, err)
	}
}

func TestApplyReceiptValidatesPlatformAndStatus(t *testing.T) {
	b := newBridge(impl.BridgeConfig{})
	mustRegisterAchievement(t, b, "first_win", "首胜", 10)
	mustLink(t, b, "psn", map[string]string{"first_win": "psn-win"})
	mustUnlock(t, b, "player-1", "first_win")

	if err := b.ApplyReceipt("pc", "rc-1", impl.ReceiptAccepted); !errors.Is(err, impl.ErrUnknownPlatform) {
		t.Fatalf("unknown platform error = %v, want ErrUnknownPlatform", err)
	}
	if err := b.ApplyReceipt("psn", "  ", impl.ReceiptAccepted); !errors.Is(err, impl.ErrInvalidReceipt) {
		t.Fatalf("blank receipt error = %v, want ErrInvalidReceipt", err)
	}
	if err := b.ApplyReceipt("psn", "rc-1", "maybe"); !errors.Is(err, impl.ErrInvalidReceiptStatus) {
		t.Fatalf("bad status error = %v, want ErrInvalidReceiptStatus", err)
	}
	if err := b.ApplyReceipt("psn", "rc-1", impl.ReceiptAccepted); err != nil {
		t.Fatalf("valid receipt after rejected ones failed: %v", err)
	}
	st := mustStatus(t, b, "player-1", "first_win")
	if st.Tasks[0].State != impl.TaskSynced {
		t.Fatalf("task state = %s, want synced", st.Tasks[0].State)
	}
}

func TestRevokeRequiresReasonAndExistingUnlock(t *testing.T) {
	b := newBridge(impl.BridgeConfig{})
	mustRegisterAchievement(t, b, "first_win", "首胜", 10)
	mustLink(t, b, "psn", map[string]string{"first_win": "psn-win"})
	mustUnlock(t, b, "player-1", "first_win")

	if err := b.Revoke("player-1", "first_win", "  "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank reason error = %v, want ErrReasonRequired", err)
	}
	if err := b.Revoke("player-9", "first_win", "运营手工撤销"); !errors.Is(err, impl.ErrNotUnlocked) {
		t.Fatalf("unknown player error = %v, want ErrNotUnlocked", err)
	}
	if err := b.Revoke("player-1", "no_such_achievement", "运营手工撤销"); !errors.Is(err, impl.ErrNotUnlocked) {
		t.Fatalf("unknown achievement error = %v, want ErrNotUnlocked", err)
	}
}

func TestSnapshotRestoreKeepsPendingTasks(t *testing.T) {
	b := newBridge(impl.BridgeConfig{RetryDelay: 2 * time.Minute})
	mustRegisterAchievement(t, b, "first_win", "首胜", 10)
	mustRegisterAchievement(t, b, "speed_run", "极速通关", 20)
	mustLink(t, b, "psn", map[string]string{"first_win": "psn-win", "speed_run": "psn-speed"})
	mustUnlock(t, b, "player-1", "first_win")
	mustUnlock(t, b, "player-1", "speed_run")
	if err := b.ApplyReceipt("psn", "rc-1", impl.ReceiptRejected); err != nil {
		t.Fatalf("ApplyReceipt(rejected) failed: %v", err)
	}

	snap, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snap) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newBridge(impl.BridgeConfig{RetryDelay: time.Hour})
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	tasks, err := restored.Pending("psn")
	if err != nil {
		t.Fatalf("Pending after restore failed: %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("pending tasks after restore = %d, want 2", len(tasks))
	}
	firstState := mustStatus(t, restored, "player-1", "first_win")
	if firstState.Tasks[0].Attempts != 1 {
		t.Fatalf("restored attempts = %d, want 1", firstState.Tasks[0].Attempts)
	}
	if want := bridgeBase.Add(2 * time.Minute); !firstState.Tasks[0].NextAttempt.Equal(want) {
		t.Fatalf("restored next attempt = %v, want %v", firstState.Tasks[0].NextAttempt, want)
	}

	if err := restored.ApplyReceipt("psn", "rc-1", impl.ReceiptAccepted); err != nil {
		t.Fatalf("duplicate receipt after restore failed: %v", err)
	}
	firstState = mustStatus(t, restored, "player-1", "first_win")
	if firstState.Tasks[0].Attempts != 1 || firstState.Tasks[0].State != impl.TaskPending {
		t.Fatalf("restored dedup key lost: %+v", firstState.Tasks[0])
	}
	if err := restored.ApplyReceipt("psn", "rc-2", impl.ReceiptAccepted); err != nil {
		t.Fatalf("fresh receipt after restore failed: %v", err)
	}
	firstState = mustStatus(t, restored, "player-1", "first_win")
	if firstState.Tasks[0].State != impl.TaskSynced || firstState.Tasks[0].Attempts != 2 {
		t.Fatalf("task after restore sync = %+v", firstState.Tasks[0])
	}
}

func TestRestoreRejectsCorruptPayload(t *testing.T) {
	b := newBridge(impl.BridgeConfig{})
	mustRegisterAchievement(t, b, "first_win", "首胜", 10)
	mustLink(t, b, "psn", map[string]string{"first_win": "psn-win"})
	mustUnlock(t, b, "player-1", "first_win")

	if err := b.Restore([]byte("{not a snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt payload error = %v, want ErrBadSnapshot", err)
	}
	if err := b.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil payload error = %v, want ErrBadSnapshot", err)
	}
	tasks, err := b.Pending("psn")
	if err != nil {
		t.Fatalf("Pending after failed restore failed: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("failed restore damaged state, pending = %d", len(tasks))
	}
}

func TestConcurrentUnlockCreatesSingleTaskSet(t *testing.T) {
	b := newBridge(impl.BridgeConfig{})
	mustRegisterAchievement(t, b, "first_win", "首胜", 10)
	mustLink(t, b, "psn", map[string]string{"first_win": "psn-win"})
	mustLink(t, b, "xbox", map[string]string{"first_win": "xbox-win"})

	const workers = 8
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := b.Unlock("player-1", "first_win")
			errs[i] = err
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent unlock %d failed: %v", i, err)
		}
	}
	st := mustStatus(t, b, "player-1", "first_win")
	if len(st.Tasks) != 2 {
		t.Fatalf("tasks after concurrent unlock = %d, want 2", len(st.Tasks))
	}
	seen := map[string]bool{}
	for _, task := range st.Tasks {
		if seen[task.ID] {
			t.Fatalf("duplicate task id %s after concurrent unlock", task.ID)
		}
		seen[task.ID] = true
	}
	psnTasks, err := b.Pending("psn")
	if err != nil {
		t.Fatalf("Pending(psn) failed: %v", err)
	}
	xboxTasks, err := b.Pending("xbox")
	if err != nil {
		t.Fatalf("Pending(xbox) failed: %v", err)
	}
	if len(psnTasks) != 1 || len(xboxTasks) != 1 {
		t.Fatalf("pending tasks = %d/%d, want 1/1", len(psnTasks), len(xboxTasks))
	}
}
