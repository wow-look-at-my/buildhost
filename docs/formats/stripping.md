# Binary debug-info stripping

`internal/strip/`. Extracted verbatim from CLAUDE.md. Paragraph breaks go at the existing topic boundaries. No wording changed.

stripping of the Binary debug info, implemented **natively in Go** (`elf.go`). It does NOT shell out to strip(1) or objcopy(1) any more. `StripReader` and `StripReaderDebug` spool a reader to a temp, run the file-based `Strip`, and stream the stripped or debug file back.

## Why native

The production image is distroless and ships no binutils. The old shell-out `Available()` was therefore always false there. Stripping silently no-opped in production for weeks, and live `dl.pazer.build` still answers `X-Debug-Symbols: unavailable` on every artifact. `fmt=symbols` did not work at all. The documented design says stripping happens at download time. In-process makes the behavior same everywhere buildhost runs.

It is also the permanent fix for the BFD hole. strip. Objcopy accept PE/COFF and Mach-O, and they REWRITE them instead of a failure. That is how a Cosmopolitan APE artifact, a well-formed PE32+ to BFD, was served at about half size, corrupt and NON-REPRODUCIBLE. Two GETs of one immutable URL differed. A Homebrew formula's cached sha256 can never match it. `brew install` then failed the checksum on any host with binutils, and only the distroless prod image was spared.

`Strip` parses ELF64 itself and refuses anything else (`ErrNotELF`, `ErrUnsupportedELF`). A non-ELF artifact is therefore served byte-for-byte as uploaded.

## What it does

Drop the non-`SHF_ALLOC` debug and symbol sections. Keep everything else. Rewrite the section table. An allocated section NEVER moves. A program header addresses it by file offset, so a relocation breaks execution. The whole transformation is therefore "copy the allocated prefix verbatim, re-emit the rest".

`.shstrtab` is kept as it is. A stripped file therefore still contains the NAMES of the dropped sections as bytes. A substring search for `.debug_info` is not a valid check. Read the section table instead. The debug companion mirrors `objcopy --only-keep-debug`. Every section header is retained, an allocated one becomes `SHT_NOBITS`, and the program-header fields are cleared.

Leaving those fields makes the file unparseable.

Tests EXECUTE the stripped binary instead of an inspection of it. They pin determinism, because a download's sha256 is baked into a Homebrew formula and the APT index. They also pin the invariant that an allocated section keeps its offset. Failures are never swallowed. `LogSkipped` logs a non-ELF skip at debug and any other failure at WARN. Silence at these call sites is exactly what hid the breakage for weeks.

Both download paths peek the ELF magic with `LooksELF` BEFORE they spool. An upload that is not an ELF therefore costs no disk round-trip. It is the only kind that passes its stored zstd stream through. An ELF never does: its payload is the stripped, packed binary under every coding. Depth: `docs/http/static-endpoint.md`.

## Packing

The raw download of an ELF is stripped and then packed with the UPX packer (`internal/pack`). Packing a stripped Go binary shrinks it well below the upload and removes the debug payload in one step.

UPX is a separate GPL program, and the image ships it as its own executable at `/usr/local/lib/buildhost/upx`, with its license texts under `/usr/local/share/licenses/upx`. The server runs it. No GPL code is linked into buildhost. `BUILDHOST_UPX` names a different packer, and `upx` on `PATH` is the last resort. A host with none of those serves the stripped binary, which is still smaller than the upload, and the server says so once at startup.

A pack never runs inside a request. One background pack per artifact serves every download that waits for it, under a slot bound, a timeout and the per-client allowance. A download that cannot have the packed binary in time gets the stripped one with `Cache-Control: no-store`. Depth: `docs/http/static-endpoint.md`.

A packed output is only served after it is proven to be the same program. `Packer.Pack` unpacks the result and requires the result of THAT to be the stripped input byte for byte. It requires the packed file to still be the input's container format. Any failure, or an output that will not be smaller, leaves the caller with the stripped bytes it already trusts. Packing an already-packed input therefore cannot corrupt anything.

An APE is never offered to the packer. UPX cannot pack one and keep it an APE, so the offer only copied the whole file to scratch to hear a refusal. An APE is served as uploaded.

`Pack` tells a refusal from a failure. An exit with a status is the packer's answer for the input. The stripped binary is then the payload. A packer that the timeout stopped, or that a signal killed, gave no answer, and a later download starts a new pack.

Packing is deterministic for an input and a packer release, and every cached variant is keyed by the payload transform version. A change to either step therefore invalidates the cached bodies rather than serving an old shape.
