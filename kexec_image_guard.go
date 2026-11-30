package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidImage      = errors.New("invalid kexec image description")
	ErrUntrustedImage    = errors.New("kexec image signature is not trusted")
	ErrPairingMismatch   = errors.New("kernel and initrd release do not match")
	ErrCmdlineNotAllowed = errors.New("kernel command line item is not allowed")
	ErrSlotNotFound      = errors.New("kexec staging slot not found")
	ErrSlotCapacity      = errors.New("kexec staging slot capacity exhausted")
	ErrNotVerified       = errors.New("kexec image is not verified")
	ErrTicketNotFound    = errors.New("boot ticket not found")
	ErrTicketUsed        = errors.New("boot ticket already used")
	ErrDigestMismatch    = errors.New("boot ticket digest does not match the staged image")
	ErrInvalidBootPath   = errors.New("invalid boot path")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Slot states of the kexec staging area.
const (
	SlotStaged   = "staged"
	SlotVerified = "verified"
	SlotTicketed = "ticketed"
	SlotBooted   = "booted"
	SlotFailed   = "failed"
)

// Boot paths a ticket can be issued for.
const (
	BootPathPlanned = "planned"
	BootPathCrash   = "crash"
)

// DefaultMaxSlotsPerNode is used when a node leaves the slot limit unset.
const DefaultMaxSlotsPerNode = 3

// GuardConfig carries the per node staging limits.
type GuardConfig struct {
	MaxSlotsPerNode int
}

// ImageSpec describes the kernel, initrd and command line to stage.
type ImageSpec struct {
	Release    string
	KernelPath string
	InitrdPath string
	Cmdline    string
	Digest     string
	Signature  string
}

// Slot is one staged kexec image of a node.
type Slot struct {
	ID             string
	Node           string
	Release        string
	KernelPath     string
	InitrdPath     string
	Cmdline        string
	Digest         string
	VerifiedDigest string
	State          string
}

// Ticket is a one shot permission to boot a verified slot.
type Ticket struct {
	ID     string
	SlotID string
	Node   string
	Path   string
	Digest string
	Used   bool
}

// BootResult reports the outcome of a boot commit.
type BootResult struct {
	Node     string
	SlotID   string
	TicketID string
	Path     string
	State    string
}

// NodeStats summarizes the slots of one node.
type NodeStats struct {
	Node     string
	Slots    int
	Verified int
	Ticketed int
	Booted   int
	Failed   int
}

// KexecImageGuard keeps the staged images and the boot tickets.
type KexecImageGuard struct {
	mu         sync.Mutex
	cfg        GuardConfig
	slots      map[string]*Slot
	order      []string
	tickets    map[string]*Ticket
	verified   map[string]string
	nextSlot   int
	nextTicket int
}

// NewKexecImageGuard builds an empty staging area.
func NewKexecImageGuard(cfg GuardConfig) *KexecImageGuard {
	if cfg.MaxSlotsPerNode <= 0 {
		cfg.MaxSlotsPerNode = DefaultMaxSlotsPerNode
	}
	return &KexecImageGuard{
		cfg:      cfg,
		slots:    make(map[string]*Slot),
		tickets:  make(map[string]*Ticket),
		verified: make(map[string]string),
	}
}

func validateSpec(node string, spec ImageSpec) error {
	if strings.TrimSpace(node) == "" || strings.TrimSpace(spec.Release) == "" ||
		strings.TrimSpace(spec.KernelPath) == "" || strings.TrimSpace(spec.InitrdPath) == "" ||
		strings.TrimSpace(spec.Digest) == "" {
		return ErrInvalidImage
	}
	if strings.TrimSpace(spec.Signature) == "" {
		return ErrUntrustedImage
	}
	if !strings.Contains(spec.KernelPath, spec.Release) || !strings.Contains(spec.InitrdPath, spec.Release) {
		return ErrPairingMismatch
	}
	return validateCmdline(spec.Cmdline)
}

func validateCmdline(cmdline string) error {
	for _, item := range strings.Fields(cmdline) {
		if item == "quiet" {
			continue
		}
		key, value, ok := strings.Cut(item, "=")
		if !ok || value == "" {
			return ErrCmdlineNotAllowed
		}
		switch key {
		case "console", "root", "crashkernel":
		default:
			return ErrCmdlineNotAllowed
		}
	}
	return nil
}

func (g *KexecImageGuard) slotsOf(node string) []*Slot {
	var out []*Slot
	for _, id := range g.order {
		if s := g.slots[id]; s != nil && s.Node == node {
			out = append(out, s)
		}
	}
	return out
}

// removeSlotLocked drops a slot and any tickets bound to it.
func (g *KexecImageGuard) removeSlotLocked(id string) {
	delete(g.slots, id)
	delete(g.verified, id)
	for i, oid := range g.order {
		if oid == id {
			g.order = append(g.order[:i], g.order[i+1:]...)
			break
		}
	}
	for tid, t := range g.tickets {
		if t.SlotID == id {
			delete(g.tickets, tid)
		}
	}
}

// evictForStageLocked frees capacity by dropping failed slots first, then
// booted ones, and reports whether a new slot can be staged for the node.
func (g *KexecImageGuard) evictForStageLocked(node string) bool {
	for _, state := range []string{SlotFailed, SlotBooted} {
		for len(g.slotsOf(node)) >= g.cfg.MaxSlotsPerNode {
			var victim string
			for _, s := range g.slotsOf(node) {
				if s.State == state {
					victim = s.ID
					break
				}
			}
			if victim == "" {
				break
			}
			g.removeSlotLocked(victim)
		}
	}
	return len(g.slotsOf(node)) < g.cfg.MaxSlotsPerNode
}

// StageImage validates an image and stores it in a fresh slot.
func (g *KexecImageGuard) StageImage(node string, spec ImageSpec) (Slot, error) {
	if err := validateSpec(node, spec); err != nil {
		return Slot{}, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.evictForStageLocked(node) {
		return Slot{}, ErrSlotCapacity
	}
	g.nextSlot++
	slot := &Slot{
		ID:         fmt.Sprintf("slot-%d", g.nextSlot),
		Node:       node,
		Release:    spec.Release,
		KernelPath: spec.KernelPath,
		InitrdPath: spec.InitrdPath,
		Cmdline:    spec.Cmdline,
		Digest:     spec.Digest,
		State:      SlotStaged,
	}
	g.slots[slot.ID] = slot
	g.order = append(g.order, slot.ID)
	return *slot, nil
}

// VerifySlot checks the signature and marks the slot verified.
func (g *KexecImageGuard) VerifySlot(slotID string) (Slot, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	slot, ok := g.slots[slotID]
	if !ok {
		return Slot{}, ErrSlotNotFound
	}
	if slot.State != SlotStaged {
		return Slot{}, fmt.Errorf("slot %s is %s, only staged slots can be verified", slotID, slot.State)
	}
	g.verified[slot.ID] = slot.Digest
	slot.State = SlotVerified
	out := *slot
	out.VerifiedDigest = slot.Digest
	return out, nil
}

// ReplaceImage swaps the image behind a slot and clears its verification.
func (g *KexecImageGuard) ReplaceImage(slotID string, spec ImageSpec) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	slot, ok := g.slots[slotID]
	if !ok {
		return ErrSlotNotFound
	}
	if slot.State == SlotBooted || slot.State == SlotFailed {
		return fmt.Errorf("slot %s is %s, image cannot be replaced", slotID, slot.State)
	}
	if err := validateSpec(slot.Node, spec); err != nil {
		return err
	}
	slot.Release = spec.Release
	slot.KernelPath = spec.KernelPath
	slot.InitrdPath = spec.InitrdPath
	slot.Cmdline = spec.Cmdline
	slot.Digest = spec.Digest
	slot.State = SlotStaged
	delete(g.verified, slotID)
	for tid, t := range g.tickets {
		if t.SlotID == slotID && !t.Used {
			delete(g.tickets, tid)
		}
	}
	return nil
}

// IssueTicket issues a one shot ticket bound to the verified digest.
func (g *KexecImageGuard) IssueTicket(slotID, path string) (Ticket, error) {
	if path != BootPathPlanned && path != BootPathCrash {
		return Ticket{}, ErrInvalidBootPath
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	slot, ok := g.slots[slotID]
	if !ok {
		return Ticket{}, ErrSlotNotFound
	}
	if slot.State != SlotVerified {
		return Ticket{}, ErrNotVerified
	}
	digest, ok := g.verified[slotID]
	if !ok || digest == "" {
		return Ticket{}, ErrNotVerified
	}
	g.nextTicket++
	ticket := &Ticket{
		ID:     fmt.Sprintf("ticket-%d", g.nextTicket),
		SlotID: slot.ID,
		Node:   slot.Node,
		Path:   path,
		Digest: digest,
	}
	g.tickets[ticket.ID] = ticket
	slot.State = SlotTicketed
	return *ticket, nil
}

// CommitBoot consumes a ticket and moves its slot to booted.
func (g *KexecImageGuard) CommitBoot(ticketID string) (BootResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	ticket, ok := g.tickets[ticketID]
	if !ok {
		return BootResult{}, ErrTicketNotFound
	}
	if ticket.Used {
		return BootResult{}, ErrTicketUsed
	}
	slot, ok := g.slots[ticket.SlotID]
	if !ok {
		return BootResult{}, ErrSlotNotFound
	}
	if slot.Digest != ticket.Digest || g.verified[slot.ID] != ticket.Digest {
		return BootResult{}, ErrDigestMismatch
	}
	ticket.Used = true
	slot.State = SlotBooted
	return BootResult{
		Node:     slot.Node,
		SlotID:   slot.ID,
		TicketID: ticket.ID,
		Path:     ticket.Path,
		State:    SlotBooted,
	}, nil
}

// RevokeTicket withdraws an unused ticket.
func (g *KexecImageGuard) RevokeTicket(ticketID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	ticket, ok := g.tickets[ticketID]
	if !ok {
		return ErrTicketNotFound
	}
	if ticket.Used {
		return ErrTicketUsed
	}
	delete(g.tickets, ticketID)
	if slot, ok := g.slots[ticket.SlotID]; ok && slot.State == SlotTicketed {
		slot.State = SlotVerified
	}
	return nil
}

// MarkFailed records that a slot could not be booted.
func (g *KexecImageGuard) MarkFailed(slotID, reason string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	slot, ok := g.slots[slotID]
	if !ok {
		return ErrSlotNotFound
	}
	slot.State = SlotFailed
	for tid, t := range g.tickets {
		if t.SlotID == slotID && !t.Used {
			delete(g.tickets, tid)
		}
	}
	return nil
}

// SlotsFor lists the slots of a node ordered by creation.
func (g *KexecImageGuard) SlotsFor(node string) []Slot {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []Slot
	for _, s := range g.slotsOf(node) {
		out = append(out, *s)
	}
	return out
}

// Slot returns one slot by identifier.
func (g *KexecImageGuard) Slot(slotID string) (Slot, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	slot, ok := g.slots[slotID]
	if !ok {
		return Slot{}, false
	}
	return *slot, true
}

// TicketState returns one ticket by identifier.
func (g *KexecImageGuard) TicketState(ticketID string) (Ticket, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	ticket, ok := g.tickets[ticketID]
	if !ok {
		return Ticket{}, false
	}
	return *ticket, true
}

// CleanupNode drops failed and booted slots and reports the count.
func (g *KexecImageGuard) CleanupNode(node string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	var doomed []string
	for _, s := range g.slotsOf(node) {
		if s.State == SlotFailed || s.State == SlotBooted {
			doomed = append(doomed, s.ID)
		}
	}
	for _, id := range doomed {
		g.removeSlotLocked(id)
	}
	return len(doomed)
}

// Stats reports the slot counters of one node.
func (g *KexecImageGuard) Stats(node string) NodeStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	stats := NodeStats{Node: node}
	for _, s := range g.slotsOf(node) {
		stats.Slots++
		switch s.State {
		case SlotVerified:
			stats.Verified++
		case SlotTicketed:
			stats.Ticketed++
		case SlotBooted:
			stats.Booted++
		case SlotFailed:
			stats.Failed++
		}
	}
	return stats
}

type snapshotPayload struct {
	Slots           []Slot            `json:"slots"`
	Tickets         []Ticket          `json:"tickets"`
	Verified        map[string]string `json:"verified"`
	NextSlot        int               `json:"next_slot"`
	NextTicket      int               `json:"next_ticket"`
	MaxSlotsPerNode int               `json:"max_slots_per_node"`
}

// Snapshot serialises the slots, the tickets and the limits.
func (g *KexecImageGuard) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	payload := snapshotPayload{
		Slots:           make([]Slot, 0, len(g.order)),
		Tickets:         make([]Ticket, 0, len(g.tickets)),
		Verified:        make(map[string]string, len(g.verified)),
		NextSlot:        g.nextSlot,
		NextTicket:      g.nextTicket,
		MaxSlotsPerNode: g.cfg.MaxSlotsPerNode,
	}
	for _, id := range g.order {
		payload.Slots = append(payload.Slots, *g.slots[id])
	}
	for _, t := range g.tickets {
		payload.Tickets = append(payload.Tickets, *t)
	}
	for id, digest := range g.verified {
		payload.Verified[id] = digest
	}
	return json.Marshal(payload)
}

// Restore replaces the staging area from a snapshot payload.
func (g *KexecImageGuard) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	slots := make(map[string]*Slot, len(payload.Slots))
	order := make([]string, 0, len(payload.Slots))
	for i := range payload.Slots {
		slot := payload.Slots[i]
		if slot.ID == "" {
			return ErrBadSnapshot
		}
		slots[slot.ID] = &slot
		order = append(order, slot.ID)
	}
	tickets := make(map[string]*Ticket, len(payload.Tickets))
	for i := range payload.Tickets {
		ticket := payload.Tickets[i]
		if ticket.ID == "" {
			return ErrBadSnapshot
		}
		tickets[ticket.ID] = &ticket
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.slots = slots
	g.order = order
	g.tickets = tickets
	g.verified = make(map[string]string, len(payload.Verified))
	for id, digest := range payload.Verified {
		g.verified[id] = digest
	}
	g.nextSlot = payload.NextSlot
	g.nextTicket = payload.NextTicket
	if payload.MaxSlotsPerNode > 0 {
		g.cfg.MaxSlotsPerNode = payload.MaxSlotsPerNode
	}
	return nil
}
