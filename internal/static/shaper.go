// maxPlainMemo bounds the memory of artifacts whose payload is not a cache entry.

package static

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/buildhost/internal/exeformat"
	"github.com/wow-look-at-my/buildhost/internal/pack"
	"github.com/wow-look-at-my/buildhost/internal/recompress"
	"github.com/wow-look-at-my/buildhost/internal/storage"
	"github.com/wow-look-at-my/buildhost/internal/strip"
)

// maxPlainMemo bounds the memory of artifacts whose payload is not a cache entry.
const maxPlainMemo = 1024

// BinaryPacker shrinks a stripped binary into dst, reporting false when the
// result would not be a smaller copy of the same executable.
type BinaryPacker interface {
	Pack(ctx context.Context, src, dst string) (bool, error)
}

// PackLimits bound the packer.
type PackLimits struct {
	// Wait is how long a download waits for the packer.
	Wait time.Duration
	// Timeout is how long one pack may run. Zero means no limit.
	Timeout time.Duration
	// Slots is how many packs run at the same time. Zero turns packing off.
	Slots int
}

var defaultPackLimits = PackLimits{Wait: 30 * time.Second, Timeout: 10 * time.Minute, Slots: 2}

// Shaper is the server's download-time transform set: the cache of packed
// binaries and compressed responses, the per-IP throttle and the packer.
type Shaper struct {
	Cache    *recompress.Cache
	Throttle *recompress.Limiter
	Pack     BinaryPacker
	// Limits returns the packer limits in use. Nil means the defaults.
	Limits func() PackLimits

	mu      sync.Mutex
	jobs    map[string]*packJob
	plain   map[string]plainKind
	running int
	slot    *sync.Cond
}

// plainKind says what an artifact serves when its payload is not a cache entry.
type plainKind int

const (
	plainUnknown plainKind = iota
	// plainVerbatim: strip refused the upload, so the payload is the upload.
	plainVerbatim
	// plainStripped: the payload does not fit in the cache.
	plainStripped
)

type packOutcome int

const (
	// packFailed: no result, and a later pack can succeed.
	packFailed packOutcome = iota
	// packCached: the payload is in the cache.
	packCached
	// packVerbatim: the payload is the upload.
	packVerbatim
	// packStrippedOnly: the payload is the stripped binary, uncached.
	packStrippedOnly
)

// packJob is one pack that every download of the same artifact shares.
type packJob struct {
	done    chan struct{}
	outcome packOutcome
}

func (s *Shaper) limits() PackLimits {
	if s != nil && s.Limits != nil {
		return s.Limits()
	}
	return defaultPackLimits
}

// packer is the packer to use. A nil Pack means the UPX the host has.
func (s *Shaper) packer() BinaryPacker {
	if s.Pack == nil {
		return pack.Default()
	}
	return s.Pack
}

// recompressionAllowed reports whether ip may start new packing or
// compression work. A server without a limiter never throttles.
func (s *Shaper) recompressionAllowed(ip string) bool {
	if s == nil || s.Throttle == nil {
		return true
	}
	return s.Throttle.Allow(ip)
}

func (s *Shaper) plainKind(key string) plainKind {
	if s == nil {
		return plainUnknown
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.plain[key]
}

func (s *Shaper) setPlain(key string, kind plainKind) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.plain == nil || len(s.plain) >= maxPlainMemo {
		s.plain = map[string]plainKind{}
	}
	s.plain[key] = kind
}

type payloadState int

const (
	// payloadCanonical: the bytes this URL serves every time.
	payloadCanonical payloadState = iota
	// payloadDegraded: the stripped binary, while the packer has no result.
	payloadDegraded
	// payloadVerbatim: the upload itself is the payload.
	payloadVerbatim
)

// payload is the bytes a raw download of an executable serves before transfer coding.
type payload struct {
	f     *os.File
	size  int64
	temp  string
	state payloadState
}

func (p *payload) Close() {
	if p.f != nil {
		p.f.Close()
	}
	if p.temp != "" {
		os.Remove(p.temp)
	}
}

func identityKey(storageKey string) string {
	return recompress.Key(storageKey, pack.TransformVersion, string(codingIdentity), false)
}

// cached opens the packed payload of an artifact.
func (s *Shaper) cached(storageKey string) *payload {
	if s == nil || s.Cache == nil {
		return nil
	}
	f, size, ok := s.Cache.Open(identityKey(storageKey))
	if !ok {
		return nil
	}
	return &payload{f: f, size: size, state: payloadCanonical}
}

// peekHead reads the leading bytes of a stored artifact.
func peekHead(ctx context.Context, store storage.Storage, key string) ([]byte, error) {
	rc, _, err := store.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	buf := make([]byte, exeformat.SniffLen)
	n, err := io.ReadFull(rc, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf[:n], nil
}

// executablePayload returns what a raw download of an ELF serves. The packed
// binary comes from the cache. A miss starts one pack that every download of
// the artifact shares, and the download waits for it. A download that cannot
// have the packed binary in time gets the stripped one, marked degraded, so
// that no cache keeps it for the URL.
func (s *Shaper) executablePayload(ctx context.Context, store storage.Storage, artifact db.Artifact, tmpDir, ip string) (*payload, error) {
	key := artifact.StorageKey
	if p := s.cached(key); p != nil {
		return p, nil
	}
	switch s.plainKind(key) {
	case plainVerbatim:
		return &payload{state: payloadVerbatim}, nil
	case plainStripped:
		return s.strippedPayload(ctx, store, artifact, tmpDir, payloadCanonical)
	}
	limits := s.limits()
	if s == nil || s.Cache == nil || limits.Slots <= 0 {
		return s.strippedPayload(ctx, store, artifact, tmpDir, payloadCanonical)
	}

	job := s.joinPack(store, artifact, tmpDir, ip)
	if job == nil {
		slog.WarnContext(ctx, "no pack was started, because the client is over its allowance; the stripped binary is served uncached",
			"storage_key", key, "client", ip)
		return s.strippedPayload(ctx, store, artifact, tmpDir, payloadDegraded)
	}
	timer := time.NewTimer(limits.Wait)
	defer timer.Stop()
	select {
	case <-job.done:
	case <-timer.C:
		slog.WarnContext(ctx, "the packer did not finish inside the wait; the stripped binary is served uncached and the pack goes on",
			"storage_key", key, "wait", limits.Wait)
		return s.strippedPayload(ctx, store, artifact, tmpDir, payloadDegraded)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	switch job.outcome {
	case packCached:
		if p := s.cached(key); p != nil {
			return p, nil
		}
	case packVerbatim:
		return &payload{state: payloadVerbatim}, nil
	case packStrippedOnly:
		return s.strippedPayload(ctx, store, artifact, tmpDir, payloadCanonical)
	}
	return s.strippedPayload(ctx, store, artifact, tmpDir, payloadDegraded)
}

// strippedPayload strips the upload for one request. An upload that strip
// refuses is served as it is.
func (s *Shaper) strippedPayload(ctx context.Context, store storage.Storage, artifact db.Artifact, tmpDir string, state payloadState) (*payload, error) {
	path, err := stripToFile(ctx, store, artifact.StorageKey, tmpDir)
	if errors.Is(err, errNotStrippable) {
		s.setPlain(artifact.StorageKey, plainVerbatim)
		return &payload{state: payloadVerbatim}, nil
	}
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		os.Remove(path)
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	return &payload{f: f, size: info.Size(), temp: path, state: state}, nil
}

var (
	errNotStrippable    = errors.New("static: strip refused the upload")
	errArtifactNotFound = fmt.Errorf("artifact not found: %w", errNotThere)
)

// errNotThere marks a failure that means the request names nothing that exists.
var errNotThere = errors.New("static: nothing to serve")

// stripToFile writes the stripped upload to a temporary file.
func stripToFile(ctx context.Context, store storage.Storage, key, tmpDir string) (string, error) {
	rc, _, err := store.Get(ctx, key)
	if err != nil {
		return "", errArtifactNotFound
	}
	res, err := strip.StripFile(rc, tmpDir)
	rc.Close()
	if err != nil {
		strip.LogSkipped(ctx, key, err)
		return "", errNotStrippable
	}
	os.Remove(res.DebugPath)
	return res.StrippedPath, nil
}

// joinPack returns the pack in flight for the artifact, and starts one when
// there is none. Only a start spends the allowance of the client. Nil means
// the client may not start one.
func (s *Shaper) joinPack(store storage.Storage, artifact db.Artifact, tmpDir, ip string) *packJob {
	key := artifact.StorageKey
	s.mu.Lock()
	job := s.jobs[key]
	s.mu.Unlock()
	if job != nil {
		return job
	}
	if !s.recompressionAllowed(ip) {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if job := s.jobs[key]; job != nil {
		return job
	}
	if s.jobs == nil {
		s.jobs = map[string]*packJob{}
	}
	job = &packJob{done: make(chan struct{})}
	s.jobs[key] = job
	go s.runPack(job, store, key, tmpDir)
	return job
}

// runPack does one pack in the background. No request owns it, so a client
// that leaves does not stop the work the next client needs.
func (s *Shaper) runPack(job *packJob, store storage.Storage, key, tmpDir string) {
	defer func() {
		s.mu.Lock()
		delete(s.jobs, key)
		s.mu.Unlock()
		close(job.done)
	}()
	s.enterSlot()
	defer s.leaveSlot()

	ctx := context.Background()
	if timeout := s.limits().Timeout; timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	job.outcome = s.pack(ctx, store, key, tmpDir)
}

// enterSlot waits for one of the pack slots.
func (s *Shaper) enterSlot() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.slot == nil {
		s.slot = sync.NewCond(&s.mu)
	}
	for s.running >= max(1, s.limits().Slots) {
		s.slot.Wait()
	}
	s.running++
}

func (s *Shaper) leaveSlot() {
	s.mu.Lock()
	s.running--
	s.mu.Unlock()
	s.slot.Broadcast()
}

// pack strips and packs one artifact and puts the result in the cache. A
// refusal is the packer's answer for the input, so the stripped binary is
// then the cached payload. A failure caches nothing.
func (s *Shaper) pack(ctx context.Context, store storage.Storage, key, tmpDir string) packOutcome {
	stripped, err := stripToFile(ctx, store, key, tmpDir)
	if errors.Is(err, errNotStrippable) {
		s.setPlain(key, plainVerbatim)
		return packVerbatim
	}
	if err != nil {
		slog.ErrorContext(ctx, "packing a download failed before the strip", "storage_key", key, "error", err)
		return packFailed
	}
	final := stripped
	dst, err := tempName(tmpDir, "packed-*")
	if err != nil {
		os.Remove(stripped)
		slog.ErrorContext(ctx, "packing a download failed: no scratch file", "storage_key", key, "error", err)
		return packFailed
	}
	packed, err := s.packer().Pack(ctx, stripped, dst)
	switch {
	case packed:
		os.Remove(stripped)
		final = dst
	case err != nil && !pack.Permanent(err):
		os.Remove(dst)
		os.Remove(stripped)
		slog.ErrorContext(ctx, "packing a download failed; the stripped binary is served uncached until a pack succeeds",
			"storage_key", key, "error", err)
		return packFailed
	default:
		os.Remove(dst)
		if err != nil && !errors.Is(err, pack.ErrNotSmaller) && !errors.Is(err, pack.ErrUnavailable) {
			slog.WarnContext(ctx, "the packer refused a binary; the stripped binary is served", "storage_key", key, "error", err)
		}
	}
	_, err = s.Cache.Insert(identityKey(key), final)
	switch {
	case err == nil:
		return packCached
	case errors.Is(err, recompress.ErrTooLarge):
		os.Remove(final)
		s.setPlain(key, plainStripped)
		slog.WarnContext(ctx, "a packed binary is larger than the cache; the stripped binary is served",
			"storage_key", key, "cache_bytes", s.Cache.Limit())
		return packStrippedOnly
	default:
		os.Remove(final)
		slog.ErrorContext(ctx, "a packed binary did not enter the cache; the stripped binary is served uncached",
			"storage_key", key, "error", err)
		return packFailed
	}
}

// tempName returns an unused path in tmpDir without creating the file.
func tempName(tmpDir, pattern string) (string, error) {
	f, err := os.CreateTemp(tmpDir, pattern)
	if err != nil {
		return "", err
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return name, nil
}
