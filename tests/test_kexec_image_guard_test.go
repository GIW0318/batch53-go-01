package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-safety-sys2-02"
)

func newKexecGuard(t *testing.T, maxSlots int) *impl.KexecImageGuard {
	t.Helper()
	g := impl.NewKexecImageGuard(impl.GuardConfig{MaxSlotsPerNode: maxSlots})
	if g == nil {
		t.Fatalf("NewKexecImageGuard returned nil")
	}
	return g
}

func kexecSpec(release string) impl.ImageSpec {
	return impl.ImageSpec{
		Release:    release,
		KernelPath: "/boot/vmlinuz-" + release,
		InitrdPath: "/boot/initrd.img-" + release,
		Cmdline:    "quiet console=ttyS0 root=/dev/vg/root crashkernel=256M",
		Digest:     "sha256:" + release,
		Signature:  "sig:release-key",
	}
}

func stageImage(t *testing.T, g *impl.KexecImageGuard, node string, spec impl.ImageSpec) impl.Slot {
	t.Helper()
	slot, err := g.StageImage(node, spec)
	if err != nil {
		t.Fatalf("StageImage(%s) failed: %v", node, err)
	}
	return slot
}

func verifyImage(t *testing.T, g *impl.KexecImageGuard, slotID string) impl.Slot {
	t.Helper()
	slot, err := g.VerifySlot(slotID)
	if err != nil {
		t.Fatalf("VerifySlot(%s) failed: %v", slotID, err)
	}
	return slot
}

func TestStageImageBindsFieldsAndState(t *testing.T) {
	g := newKexecGuard(t, 4)
	spec := kexecSpec("6.8.0-45")

	slot := stageImage(t, g, "node-1", spec)
	if slot.ID == "" {
		t.Fatalf("staged slot has empty id")
	}
	if slot.Node != "node-1" || slot.Release != "6.8.0-45" || slot.KernelPath != spec.KernelPath || slot.InitrdPath != spec.InitrdPath {
		t.Fatalf("slot binding = %+v", slot)
	}
	if slot.Digest != spec.Digest || slot.State != impl.SlotStaged {
		t.Fatalf("slot digest/state = %q/%q, want %q/%q", slot.Digest, slot.State, spec.Digest, impl.SlotStaged)
	}
	if slots := g.SlotsFor("node-1"); len(slots) != 1 || slots[0].ID != slot.ID {
		t.Fatalf("SlotsFor = %+v, want the staged slot", slots)
	}
	if st := g.Stats("node-1"); st.Slots != 1 || st.Verified != 0 {
		t.Fatalf("stats = %+v, want one staged slot", st)
	}
}

func TestStageRejectsUnsignedImage(t *testing.T) {
	g := newKexecGuard(t, 4)
	spec := kexecSpec("6.8.0-45")
	spec.Signature = ""

	_, err := g.StageImage("node-1", spec)
	if !errors.Is(err, impl.ErrUntrustedImage) {
		t.Fatalf("unsigned image error = %v, want ErrUntrustedImage", err)
	}
	if slots := g.SlotsFor("node-1"); len(slots) != 0 {
		t.Fatalf("slots after rejected stage = %+v, want none", slots)
	}
}

func TestStageRejectsInvalidSpec(t *testing.T) {
	g := newKexecGuard(t, 4)

	_, err := g.StageImage("  ", kexecSpec("6.8.0-45"))
	if !errors.Is(err, impl.ErrInvalidImage) {
		t.Fatalf("blank node error = %v, want ErrInvalidImage", err)
	}
	spec := kexecSpec("6.8.0-45")
	spec.Digest = ""
	_, err = g.StageImage("node-1", spec)
	if !errors.Is(err, impl.ErrInvalidImage) {
		t.Fatalf("blank digest error = %v, want ErrInvalidImage", err)
	}
}

func TestStageRejectsDisallowedCmdline(t *testing.T) {
	g := newKexecGuard(t, 4)
	spec := kexecSpec("6.8.0-45")
	spec.Cmdline = "quiet init=/bin/sh"

	_, err := g.StageImage("node-1", spec)
	if !errors.Is(err, impl.ErrCmdlineNotAllowed) {
		t.Fatalf("disallowed cmdline error = %v, want ErrCmdlineNotAllowed", err)
	}

	spec.Cmdline = "quiet console=ttyS0 root=/dev/vg/root crashkernel=256M"
	if _, err := g.StageImage("node-1", spec); err != nil {
		t.Fatalf("allowed cmdline rejected: %v", err)
	}
}

func TestStageRejectsReleasePairingMismatch(t *testing.T) {
	g := newKexecGuard(t, 4)
	spec := kexecSpec("6.8.0-45")
	spec.InitrdPath = "/boot/initrd.img-6.8.0-44"

	_, err := g.StageImage("node-1", spec)
	if !errors.Is(err, impl.ErrPairingMismatch) {
		t.Fatalf("pairing mismatch error = %v, want ErrPairingMismatch", err)
	}
}

func TestVerifySlotMarksVerifiedAndKeepsDigest(t *testing.T) {
	g := newKexecGuard(t, 4)
	spec := kexecSpec("6.8.0-45")
	slot := stageImage(t, g, "node-1", spec)

	verified := verifyImage(t, g, slot.ID)
	if verified.State != impl.SlotVerified {
		t.Fatalf("verified state = %q, want %q", verified.State, impl.SlotVerified)
	}
	if verified.VerifiedDigest != spec.Digest {
		t.Fatalf("verified digest = %q, want %q", verified.VerifiedDigest, spec.Digest)
	}
	stored, ok := g.Slot(slot.ID)
	if !ok || stored.State != impl.SlotVerified {
		t.Fatalf("stored slot = %+v ok=%v, want verified", stored, ok)
	}
	if st := g.Stats("node-1"); st.Verified != 1 {
		t.Fatalf("stats = %+v, want one verified slot", st)
	}
}

func TestIssueTicketRequiresVerifiedSlot(t *testing.T) {
	g := newKexecGuard(t, 4)
	slot := stageImage(t, g, "node-1", kexecSpec("6.8.0-45"))

	_, err := g.IssueTicket(slot.ID, impl.BootPathPlanned)
	if !errors.Is(err, impl.ErrNotVerified) {
		t.Fatalf("ticket on staged slot error = %v, want ErrNotVerified", err)
	}
}

func TestCrashPathTicketRequiresVerification(t *testing.T) {
	g := newKexecGuard(t, 4)
	slot := stageImage(t, g, "node-1", kexecSpec("6.8.0-45"))

	_, err := g.IssueTicket(slot.ID, impl.BootPathCrash)
	if !errors.Is(err, impl.ErrNotVerified) {
		t.Fatalf("crash ticket on staged slot error = %v, want ErrNotVerified", err)
	}

	verifyImage(t, g, slot.ID)
	ticket, err := g.IssueTicket(slot.ID, impl.BootPathCrash)
	if err != nil {
		t.Fatalf("crash ticket on verified slot failed: %v", err)
	}
	if ticket.Path != impl.BootPathCrash {
		t.Fatalf("ticket path = %q, want %q", ticket.Path, impl.BootPathCrash)
	}
}

func TestIssueTicketBindsBootPathAndDigest(t *testing.T) {
	g := newKexecGuard(t, 4)
	spec := kexecSpec("6.8.0-45")
	slot := stageImage(t, g, "node-1", spec)
	verifyImage(t, g, slot.ID)

	ticket, err := g.IssueTicket(slot.ID, impl.BootPathPlanned)
	if err != nil {
		t.Fatalf("IssueTicket failed: %v", err)
	}
	if ticket.ID == "" || ticket.SlotID != slot.ID || ticket.Node != "node-1" {
		t.Fatalf("ticket identity = %+v", ticket)
	}
	if ticket.Path != impl.BootPathPlanned || ticket.Digest != spec.Digest || ticket.Used {
		t.Fatalf("ticket binding = %+v, want planned path and image digest", ticket)
	}
	stored, ok := g.Slot(slot.ID)
	if !ok || stored.State != impl.SlotTicketed {
		t.Fatalf("slot after ticket = %+v ok=%v, want ticketed", stored, ok)
	}
}

func TestCommitBootUsesTicketOnceThenRejects(t *testing.T) {
	g := newKexecGuard(t, 4)
	slot := stageImage(t, g, "node-1", kexecSpec("6.8.0-45"))
	verifyImage(t, g, slot.ID)
	ticket, err := g.IssueTicket(slot.ID, impl.BootPathPlanned)
	if err != nil {
		t.Fatalf("IssueTicket failed: %v", err)
	}

	result, err := g.CommitBoot(ticket.ID)
	if err != nil {
		t.Fatalf("CommitBoot failed: %v", err)
	}
	if result.State != impl.SlotBooted || result.SlotID != slot.ID || result.Path != impl.BootPathPlanned {
		t.Fatalf("boot result = %+v", result)
	}
	stored, ok := g.Slot(slot.ID)
	if !ok || stored.State != impl.SlotBooted {
		t.Fatalf("slot after boot = %+v ok=%v, want booted", stored, ok)
	}
	if _, err := g.CommitBoot(ticket.ID); !errors.Is(err, impl.ErrTicketUsed) {
		t.Fatalf("second commit error = %v, want ErrTicketUsed", err)
	}
}

func TestRevokeTicketMakesBootFail(t *testing.T) {
	g := newKexecGuard(t, 4)
	slot := stageImage(t, g, "node-1", kexecSpec("6.8.0-45"))
	verifyImage(t, g, slot.ID)
	ticket, err := g.IssueTicket(slot.ID, impl.BootPathPlanned)
	if err != nil {
		t.Fatalf("IssueTicket failed: %v", err)
	}

	if err := g.RevokeTicket(ticket.ID); err != nil {
		t.Fatalf("RevokeTicket failed: %v", err)
	}
	if _, err := g.CommitBoot(ticket.ID); !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("commit after revoke error = %v, want ErrTicketNotFound", err)
	}
	stored, ok := g.Slot(slot.ID)
	if !ok || stored.State != impl.SlotVerified {
		t.Fatalf("slot after revoke = %+v ok=%v, want verified", stored, ok)
	}
}

func TestCleanupNodeDropsFailedAndBootedSlots(t *testing.T) {
	g := newKexecGuard(t, 4)
	keep := stageImage(t, g, "node-1", kexecSpec("6.8.0-45"))
	verifyImage(t, g, keep.ID)

	failed := stageImage(t, g, "node-1", kexecSpec("6.8.0-46"))
	if err := g.MarkFailed(failed.ID, "boot probe timed out"); err != nil {
		t.Fatalf("MarkFailed failed: %v", err)
	}

	booted := stageImage(t, g, "node-1", kexecSpec("6.8.0-47"))
	verifyImage(t, g, booted.ID)
	ticket, err := g.IssueTicket(booted.ID, impl.BootPathPlanned)
	if err != nil {
		t.Fatalf("IssueTicket failed: %v", err)
	}
	if _, err := g.CommitBoot(ticket.ID); err != nil {
		t.Fatalf("CommitBoot failed: %v", err)
	}

	if removed := g.CleanupNode("node-1"); removed != 2 {
		t.Fatalf("CleanupNode removed %d, want 2", removed)
	}
	slots := g.SlotsFor("node-1")
	if len(slots) != 1 || slots[0].ID != keep.ID {
		t.Fatalf("slots after cleanup = %+v, want only %s", slots, keep.ID)
	}
	if st := g.Stats("node-1"); st.Slots != 1 || st.Verified != 1 {
		t.Fatalf("stats after cleanup = %+v, want one verified slot", st)
	}
}

func TestStageRejectsWhenNodeSlotsFull(t *testing.T) {
	g := newKexecGuard(t, 2)
	first := stageImage(t, g, "node-1", kexecSpec("6.8.0-45"))
	verifyImage(t, g, first.ID)
	second := stageImage(t, g, "node-1", kexecSpec("6.8.0-46"))
	verifyImage(t, g, second.ID)

	_, err := g.StageImage("node-1", kexecSpec("6.8.0-47"))
	if !errors.Is(err, impl.ErrSlotCapacity) {
		t.Fatalf("full node stage error = %v, want ErrSlotCapacity", err)
	}
	slots := g.SlotsFor("node-1")
	if len(slots) != 2 {
		t.Fatalf("slots after rejected stage = %+v, want two", slots)
	}
	for _, slot := range slots {
		if slot.State != impl.SlotVerified {
			t.Fatalf("existing slot = %+v, want verified", slot)
		}
	}
}

func TestSnapshotRestorePreservesSlotsAndUsedTickets(t *testing.T) {
	g := newKexecGuard(t, 4)
	booted := stageImage(t, g, "node-1", kexecSpec("6.8.0-45"))
	verifyImage(t, g, booted.ID)
	ticket, err := g.IssueTicket(booted.ID, impl.BootPathPlanned)
	if err != nil {
		t.Fatalf("IssueTicket failed: %v", err)
	}
	if _, err := g.CommitBoot(ticket.ID); err != nil {
		t.Fatalf("CommitBoot failed: %v", err)
	}
	standby := stageImage(t, g, "node-1", kexecSpec("6.8.0-46"))
	verifyImage(t, g, standby.ID)

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewKexecImageGuard(impl.GuardConfig{MaxSlotsPerNode: 4})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	slots := restored.SlotsFor("node-1")
	if len(slots) != 2 {
		t.Fatalf("restored slots = %+v, want 2", slots)
	}
	got, ok := restored.Slot(booted.ID)
	if !ok || got.State != impl.SlotBooted {
		t.Fatalf("restored booted slot = %+v ok=%v, want booted", got, ok)
	}
	got, ok = restored.Slot(standby.ID)
	if !ok || got.State != impl.SlotVerified || got.VerifiedDigest != standby.VerifiedDigest {
		t.Fatalf("restored standby slot = %+v ok=%v, want verified", got, ok)
	}
	storedTicket, ok := restored.TicketState(ticket.ID)
	if !ok || !storedTicket.Used {
		t.Fatalf("restored ticket = %+v ok=%v, want used ticket", storedTicket, ok)
	}
	if _, err := restored.CommitBoot(ticket.ID); !errors.Is(err, impl.ErrTicketUsed) {
		t.Fatalf("commit after restore error = %v, want ErrTicketUsed", err)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	g := newKexecGuard(t, 4)
	slot := stageImage(t, g, "node-1", kexecSpec("6.8.0-45"))
	verifyImage(t, g, slot.ID)

	err := g.Restore([]byte("[this is not a snapshot"))
	if !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	slots := g.SlotsFor("node-1")
	if len(slots) != 1 || slots[0].State != impl.SlotVerified {
		t.Fatalf("slots after failed restore = %+v, want one verified slot", slots)
	}
}
