package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch53-go-safety-other-04"
)

const digitAlphabet = "0123456789"

func cipherConfig() impl.CipherConfig {
	return impl.CipherConfig{
		MaxAlphabets:     4,
		MinDomainSize:    100,
		MinLength:        2,
		MaxLength:        12,
		MaxGenerations:   3,
		MaxSnapshotBytes: 1 << 20,
	}
}

func mustAlphabet(t *testing.T, c *impl.FormatPreservingCipher, name, chars string) {
	t.Helper()
	if err := c.RegisterAlphabet(name, chars); err != nil {
		t.Fatalf("RegisterAlphabet(%q) failed: %v", name, err)
	}
}

func mustEncrypt(t *testing.T, c *impl.FormatPreservingCipher, alphabet, plain string, tweak impl.Tweak) string {
	t.Helper()
	out, err := c.Encrypt(alphabet, plain, tweak)
	if err != nil {
		t.Fatalf("Encrypt(%q) failed: %v", plain, err)
	}
	return out
}

func TestRegisterAlphabetRejectsInvalid(t *testing.T) {
	c := impl.NewFormatPreservingCipher(cipherConfig())

	cases := []struct {
		name  string
		chars string
	}{
		{" ", digitAlphabet},
		{"digits", ""},
		{"digits", "a"},
		{"digits", "aab"},
		{"digits", "ab c"},
	}
	for _, tc := range cases {
		if err := c.RegisterAlphabet(tc.name, tc.chars); !errors.Is(err, impl.ErrInvalidAlphabet) {
			t.Fatalf("RegisterAlphabet(%q,%q) error = %v, want ErrInvalidAlphabet", tc.name, tc.chars, err)
		}
	}
}

func TestRegisterAlphabetRejectsDuplicateName(t *testing.T) {
	c := impl.NewFormatPreservingCipher(cipherConfig())
	mustAlphabet(t, c, "digits", digitAlphabet)

	if err := c.RegisterAlphabet("digits", "abcdef"); !errors.Is(err, impl.ErrAlphabetExists) {
		t.Fatalf("duplicate alphabet error = %v, want ErrAlphabetExists", err)
	}
}

func TestAlphabetLimit(t *testing.T) {
	cfg := cipherConfig()
	cfg.MaxAlphabets = 1
	c := impl.NewFormatPreservingCipher(cfg)
	mustAlphabet(t, c, "digits", digitAlphabet)

	if err := c.RegisterAlphabet("letters", "abcdef"); !errors.Is(err, impl.ErrAlphabetLimit) {
		t.Fatalf("second alphabet error = %v, want ErrAlphabetLimit", err)
	}
}

func TestEncryptRejectsCharacterOutsideAlphabet(t *testing.T) {
	c := impl.NewFormatPreservingCipher(cipherConfig())
	mustAlphabet(t, c, "digits", digitAlphabet)
	tweak := impl.Tweak{Tenant: "tenant-a", Value: "v1"}

	if _, err := c.Encrypt("digits", "12a4", tweak); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("outside character error = %v, want ErrInvalidInput", err)
	}
	if _, err := c.Encrypt("digits", "12 4", tweak); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("space character error = %v, want ErrInvalidInput", err)
	}
}

func TestEncryptRejectsLengthOutOfRange(t *testing.T) {
	cfg := cipherConfig()
	cfg.MinLength = 4
	cfg.MaxLength = 6
	cfg.MinDomainSize = 10
	c := impl.NewFormatPreservingCipher(cfg)
	mustAlphabet(t, c, "digits", digitAlphabet)
	tweak := impl.Tweak{Tenant: "tenant-a", Value: "v1"}

	if _, err := c.Encrypt("digits", "123", tweak); !errors.Is(err, impl.ErrLengthOutOfRange) {
		t.Fatalf("short input error = %v, want ErrLengthOutOfRange", err)
	}
	if _, err := c.Encrypt("digits", "1234567", tweak); !errors.Is(err, impl.ErrLengthOutOfRange) {
		t.Fatalf("long input error = %v, want ErrLengthOutOfRange", err)
	}
}

func TestDomainSizeAndMinimumDomain(t *testing.T) {
	c := impl.NewFormatPreservingCipher(cipherConfig())
	mustAlphabet(t, c, "digits", digitAlphabet)

	size, err := c.DomainSize("digits", 4)
	if err != nil {
		t.Fatalf("DomainSize failed: %v", err)
	}
	if size != 10000 {
		t.Fatalf("DomainSize(digits,4) = %d, want 10000", size)
	}
	if _, err := c.DomainSize("missing", 4); !errors.Is(err, impl.ErrAlphabetNotFound) {
		t.Fatalf("unknown alphabet error = %v, want ErrAlphabetNotFound", err)
	}
	if _, err := c.DomainSize("digits", 0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero length error = %v, want ErrInvalidInput", err)
	}

	smallCfg := cipherConfig()
	smallCfg.MinDomainSize = 10
	smallCfg.MinLength = 1
	smallCfg.MaxLength = 8
	small := impl.NewFormatPreservingCipher(smallCfg)
	mustAlphabet(t, small, "binary", "ab")
	tweak := impl.Tweak{Tenant: "tenant-a", Value: "v1"}
	if _, err := small.Encrypt("binary", "abc", tweak); !errors.Is(err, impl.ErrDomainTooSmall) {
		t.Fatalf("small domain error = %v, want ErrDomainTooSmall", err)
	}
}

func TestEncryptPreservesLengthAndAlphabet(t *testing.T) {
	c := impl.NewFormatPreservingCipher(cipherConfig())
	mustAlphabet(t, c, "digits", digitAlphabet)
	tweak := impl.Tweak{Tenant: "tenant-a", Value: "v1"}
	plain := "48219375"
	out := mustEncrypt(t, c, "digits", plain, tweak)

	if len(out) != len(plain) {
		t.Fatalf("ciphertext length = %d, want %d", len(out), len(plain))
	}
	for _, r := range out {
		if !strings.ContainsRune(digitAlphabet, r) {
			t.Fatalf("ciphertext %q contains %q outside alphabet", out, r)
		}
	}
}

func TestEncryptIsDeterministic(t *testing.T) {
	c := impl.NewFormatPreservingCipher(cipherConfig())
	mustAlphabet(t, c, "digits", digitAlphabet)
	tweak := impl.Tweak{Tenant: "tenant-a", Value: "v1"}

	first := mustEncrypt(t, c, "digits", "4821", tweak)
	second := mustEncrypt(t, c, "digits", "4821", tweak)
	if first != second {
		t.Fatalf("same input produced %q and %q", first, second)
	}
}

func TestDifferentTweaksProduceDifferentCiphertext(t *testing.T) {
	c := impl.NewFormatPreservingCipher(cipherConfig())
	mustAlphabet(t, c, "digits", digitAlphabet)
	t1 := impl.Tweak{Tenant: "tenant-a", Value: "v1"}
	t2 := impl.Tweak{Tenant: "tenant-a", Value: "v2"}

	ct1 := mustEncrypt(t, c, "digits", "4821", t1)
	ct2 := mustEncrypt(t, c, "digits", "4821", t2)
	if ct1 == ct2 {
		t.Fatalf("different tweaks produced the same ciphertext %q", ct1)
	}
	if got, err := c.Decrypt("digits", ct1, t1); err != nil || got != "4821" {
		t.Fatalf("decrypt with tweak v1 = %q err=%v", got, err)
	}
	if got, err := c.Decrypt("digits", ct2, t2); err != nil || got != "4821" {
		t.Fatalf("decrypt with tweak v2 = %q err=%v", got, err)
	}
}

func TestRoundTripDecryptsPlaintext(t *testing.T) {
	c := impl.NewFormatPreservingCipher(cipherConfig())
	mustAlphabet(t, c, "digits", digitAlphabet)
	tweak := impl.Tweak{Tenant: "tenant-a", Value: "v1"}

	for _, plain := range []string{"12", "4821", "48219375"} {
		out := mustEncrypt(t, c, "digits", plain, tweak)
		got, err := c.Decrypt("digits", out, tweak)
		if err != nil {
			t.Fatalf("Decrypt(%q) failed: %v", out, err)
		}
		if got != plain {
			t.Fatalf("round trip = %q, want %q", got, plain)
		}
	}
}

func TestRotateKeyIncrementsGeneration(t *testing.T) {
	c := impl.NewFormatPreservingCipher(cipherConfig())
	mustAlphabet(t, c, "digits", digitAlphabet)

	if gen := c.KeyGeneration(); gen != 1 {
		t.Fatalf("initial generation = %d, want 1", gen)
	}
	gen, err := c.RotateKey()
	if err != nil {
		t.Fatalf("RotateKey failed: %v", err)
	}
	if gen != 2 {
		t.Fatalf("RotateKey returned %d, want 2", gen)
	}
	if got := c.KeyGeneration(); got != 2 {
		t.Fatalf("generation after rotation = %d, want 2", got)
	}
}

func TestOldCiphertextSurvivesRotation(t *testing.T) {
	c := impl.NewFormatPreservingCipher(cipherConfig())
	mustAlphabet(t, c, "digits", digitAlphabet)
	tweak := impl.Tweak{Tenant: "tenant-a", Value: "v1"}

	old := mustEncrypt(t, c, "digits", "4821", tweak)
	record, ok := c.CipherRecordFor(old)
	if !ok || record.Generation != 1 || record.AlphabetVersion != 1 {
		t.Fatalf("record before rotation = %+v ok=%v", record, ok)
	}
	if _, err := c.RotateKey(); err != nil {
		t.Fatalf("RotateKey failed: %v", err)
	}
	got, err := c.Decrypt("digits", old, tweak)
	if err != nil {
		t.Fatalf("Decrypt after rotation failed: %v", err)
	}
	if got != "4821" {
		t.Fatalf("decrypted after rotation = %q, want 4821", got)
	}
	fresh := mustEncrypt(t, c, "digits", "4821", tweak)
	freshRecord, ok := c.CipherRecordFor(fresh)
	if !ok || freshRecord.Generation != 2 {
		t.Fatalf("record after rotation = %+v ok=%v", freshRecord, ok)
	}
}

func TestRotateKeyEnforcesGenerationLimit(t *testing.T) {
	cfg := cipherConfig()
	cfg.MaxGenerations = 2
	c := impl.NewFormatPreservingCipher(cfg)
	mustAlphabet(t, c, "digits", digitAlphabet)

	if _, err := c.RotateKey(); err != nil {
		t.Fatalf("first rotation failed: %v", err)
	}
	if _, err := c.RotateKey(); !errors.Is(err, impl.ErrGenerationLimit) {
		t.Fatalf("second rotation error = %v, want ErrGenerationLimit", err)
	}
}

func TestSnapshotRestoreKeepsCipherState(t *testing.T) {
	c := impl.NewFormatPreservingCipher(cipherConfig())
	mustAlphabet(t, c, "digits", digitAlphabet)
	tweak := impl.Tweak{Tenant: "tenant-a", Value: "v1"}
	old := mustEncrypt(t, c, "digits", "4821", tweak)
	if _, err := c.RotateKey(); err != nil {
		t.Fatalf("RotateKey failed: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := impl.NewFormatPreservingCipher(cipherConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.KeyGeneration(); got != 2 {
		t.Fatalf("restored generation = %d, want 2", got)
	}
	size, err := restored.DomainSize("digits", 4)
	if err != nil || size != 10000 {
		t.Fatalf("restored DomainSize = %d err=%v, want 10000", size, err)
	}
	got, err := restored.Decrypt("digits", old, tweak)
	if err != nil || got != "4821" {
		t.Fatalf("restored Decrypt = %q err=%v", got, err)
	}

	cfg := cipherConfig()
	cfg.MaxSnapshotBytes = 8
	small := impl.NewFormatPreservingCipher(cfg)
	mustAlphabet(t, small, "digits", digitAlphabet)
	if _, err := small.Snapshot(); !errors.Is(err, impl.ErrSnapshotTooLarge) {
		t.Fatalf("oversize snapshot error = %v, want ErrSnapshotTooLarge", err)
	}
	fresh := impl.NewFormatPreservingCipher(cipherConfig())
	if err := fresh.Restore([]byte("garbage")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentEncryptDecryptStable(t *testing.T) {
	c := impl.NewFormatPreservingCipher(cipherConfig())
	mustAlphabet(t, c, "digits", digitAlphabet)

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tweak := impl.Tweak{Tenant: fmt.Sprintf("tenant-%d", i), Value: "v1"}
			out, err := c.Encrypt("digits", "4821", tweak)
			if err != nil {
				errs <- err
				return
			}
			got, err := c.Decrypt("digits", out, tweak)
			if err != nil {
				errs <- err
				return
			}
			if got != "4821" {
				errs <- fmt.Errorf("worker %d decrypted %q", i, got)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent round trip failed: %v", err)
	}
}
