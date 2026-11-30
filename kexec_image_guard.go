package task

import "errors"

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
	cfg GuardConfig
}

// NewKexecImageGuard builds an empty staging area.
func NewKexecImageGuard(cfg GuardConfig) *KexecImageGuard {
	return &KexecImageGuard{cfg: cfg}
}

// StageImage validates an image and stores it in a fresh slot.
func (g *KexecImageGuard) StageImage(node string, spec ImageSpec) (Slot, error) {
	return Slot{}, errNotImplemented
}

// VerifySlot checks the signature and marks the slot verified.
func (g *KexecImageGuard) VerifySlot(slotID string) (Slot, error) {
	return Slot{}, errNotImplemented
}

// ReplaceImage swaps the image behind a slot and clears its verification.
func (g *KexecImageGuard) ReplaceImage(slotID string, spec ImageSpec) error {
	return errNotImplemented
}

// IssueTicket issues a one shot ticket bound to the verified digest.
func (g *KexecImageGuard) IssueTicket(slotID, path string) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

// CommitBoot consumes a ticket and moves its slot to booted.
func (g *KexecImageGuard) CommitBoot(ticketID string) (BootResult, error) {
	return BootResult{}, errNotImplemented
}

// RevokeTicket withdraws an unused ticket.
func (g *KexecImageGuard) RevokeTicket(ticketID string) error {
	return errNotImplemented
}

// MarkFailed records that a slot could not be booted.
func (g *KexecImageGuard) MarkFailed(slotID, reason string) error {
	return errNotImplemented
}

// SlotsFor lists the slots of a node ordered by creation.
func (g *KexecImageGuard) SlotsFor(node string) []Slot {
	return nil
}

// Slot returns one slot by identifier.
func (g *KexecImageGuard) Slot(slotID string) (Slot, bool) {
	return Slot{}, false
}

// TicketState returns one ticket by identifier.
func (g *KexecImageGuard) TicketState(ticketID string) (Ticket, bool) {
	return Ticket{}, false
}

// CleanupNode drops failed and booted slots and reports the count.
func (g *KexecImageGuard) CleanupNode(node string) int {
	return 0
}

// Stats reports the slot counters of one node.
func (g *KexecImageGuard) Stats(node string) NodeStats {
	return NodeStats{}
}

// Snapshot serialises the slots, the tickets and the limits.
func (g *KexecImageGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the staging area from a snapshot payload.
func (g *KexecImageGuard) Restore(data []byte) error {
	return errNotImplemented
}
