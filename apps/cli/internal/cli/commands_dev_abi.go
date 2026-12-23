package cli

import (
	"bytes"
	"debug/macho"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	// Mach-O load command identifiers not exposed as typed fields in debug/macho.
	machoLCChainedFixups uint32 = 0x80000034
	machoLCDyldInfo      uint32 = 0x22
	machoLCDyldInfoOnly  uint32 = 0x80000022

	// ARM64 Mach-O relocation types.
	arm64RelocUnsigned     uint8 = 0
	arm64RelocSubtractor   uint8 = 1
	arm64RelocBranch26     uint8 = 2
	arm64RelocPointerToGOT uint8 = 7

	// Dyld chained import formats.
	dyldChainedImport         uint32 = 1
	dyldChainedImportAddend   uint32 = 2
	dyldChainedImportAddend64 uint32 = 3

	// Dyld chained pointer formats.
	dyldChainedPtrARM64E           uint16 = 1
	dyldChainedPtr64               uint16 = 2
	dyldChainedPtr32               uint16 = 3
	dyldChainedPtr32Cache          uint16 = 4
	dyldChainedPtr32Firmware       uint16 = 5
	dyldChainedPtr64Offset         uint16 = 6
	dyldChainedPtrARM64EUserland   uint16 = 7
	dyldChainedPtr64KernelCache    uint16 = 8
	dyldChainedPtrARM64EKernel     uint16 = 9
	dyldChainedPtrARM64EUserland24 uint16 = 12

	// Dyld classic bind opcodes (LC_DYLD_INFO / LC_DYLD_INFO_ONLY).
	bindOpcodeDone                          byte = 0x00
	bindOpcodeSetDylibOrdinalImm            byte = 0x10
	bindOpcodeSetDylibOrdinalULEB           byte = 0x20
	bindOpcodeSetDylibSpecialImm            byte = 0x30
	bindOpcodeSetSymbolTrailingFlagsImm     byte = 0x40
	bindOpcodeSetTypeImm                    byte = 0x50
	bindOpcodeSetAddendSLEB                 byte = 0x60
	bindOpcodeSetSegmentAndOffsetULEB       byte = 0x70
	bindOpcodeAddAddrULEB                   byte = 0x80
	bindOpcodeDoBind                        byte = 0x90
	bindOpcodeDoBindAddAddrULEB             byte = 0xA0
	bindOpcodeDoBindAddAddrImmScaled        byte = 0xB0
	bindOpcodeDoBindULEBTimesSkippingULEB   byte = 0xC0
	bindOpcodeThreaded                      byte = 0xD0
	bindSubopcodeThreadedSetBindOrdinalSize byte = 0x00
	bindSubopcodeThreadedApply              byte = 0x01
)

// readMachOOpaqueTypeSignatures parses Swift 5 TargetOpaqueTypeDescriptor
// records for every defined `*QOMQ` symbol in a Mach-O `.dylib` (linked) or `.o`
// (unlinked object) file in pure Go using debug/macho, with zero subprocesses.
//
// The returned map maps each `*QOMQ` symbol name to a canonical underlying type
// signature string whose symbolic references have been resolved to target
// symbol names (with any `l_got.` prefix stripped so `.o` and `.dylib`
// signatures match identically).
func readMachOOpaqueTypeSignatures(path string) (map[string]string, error) {
	mf, err := openMachOFile(path)
	if err != nil {
		return nil, err
	}
	defer mf.Close()

	rawFile, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer rawFile.Close()

	p := &machoOpaqueParser{
		mf:          mf,
		rawFile:     rawFile,
		isObject:    mf.Type == macho.TypeObj,
		secData:     make(map[int][]byte),
		secRelocs:   make(map[int]map[uint32][]macho.Reloc),
		addrToSym:   make(map[uint64]string),
		gotBindings: make(map[uint64]string),
	}

	if mf.Symtab != nil {
		p.syms = mf.Symtab.Syms
		p.buildSymbolIndex()
	}

	if p.isObject {
		p.buildRelocIndex()
	} else {
		p.parseChainedFixups()
		p.parseDyldInfoBindings()
	}

	out := make(map[string]string)
	for _, s := range p.syms {
		if s.Type&0xe0 != 0 || s.Name == "" {
			continue
		}
		if s.Type&0x0e != 0x0e { // N_SECT only (defined in a section)
			continue
		}
		if !strings.Contains(s.Name, "QOMQ") {
			continue
		}
		secIdx := int(s.Sect) - 1
		if secIdx < 0 || secIdx >= len(mf.Sections) {
			continue
		}
		sec := mf.Sections[secIdx]
		if sec.Seg != "__TEXT" || (sec.Name != "__constg_swiftt" && sec.Name != "__const") {
			continue
		}
		if s.Value < sec.Addr || s.Value-sec.Addr >= sec.Size {
			continue
		}
		off := uint32(s.Value - sec.Addr)
		sig, ok := p.parseOpaqueTypeDescriptor(secIdx, off)
		if !ok {
			continue
		}
		out[s.Name] = sig
	}
	return out, nil
}

type machoOpaqueParser struct {
	mf          *macho.File
	rawFile     *os.File
	isObject    bool
	syms        []macho.Symbol
	secData     map[int][]byte
	secRelocs   map[int]map[uint32][]macho.Reloc
	addrToSym   map[uint64]string
	gotBindings map[uint64]string
}

func canonicalOpaqueSymName(name string) string {
	return strings.TrimPrefix(name, "l_got.")
}

func (p *machoOpaqueParser) buildSymbolIndex() {
	for _, s := range p.syms {
		if s.Type&0xe0 != 0 || s.Name == "" {
			continue
		}
		if s.Type&0x0e != 0x0e { // N_SECT
			continue
		}
		if prev, exists := p.addrToSym[s.Value]; exists {
			// Prefer non-local / canonical symbol names when aliases share an address.
			if preferOpaqueSymName(prev, s.Name) {
				continue
			}
		}
		p.addrToSym[s.Value] = s.Name
	}
}

func preferOpaqueSymName(existing, candidate string) bool {
	existingLocal := strings.HasPrefix(existing, "l_") || strings.HasPrefix(existing, "L_")
	candLocal := strings.HasPrefix(candidate, "l_") || strings.HasPrefix(candidate, "L_")
	if !existingLocal && candLocal {
		return true
	}
	if existingLocal && !candLocal {
		return false
	}
	return len(existing) <= len(candidate)
}

func (p *machoOpaqueParser) buildRelocIndex() {
	for i, sec := range p.mf.Sections {
		if len(sec.Relocs) == 0 {
			continue
		}
		byAddr := make(map[uint32][]macho.Reloc, len(sec.Relocs))
		for _, r := range sec.Relocs {
			byAddr[r.Addr] = append(byAddr[r.Addr], r)
		}
		p.secRelocs[i] = byAddr
	}
}

func (p *machoOpaqueParser) sectionData(secIdx int) ([]byte, bool) {
	if secIdx < 0 || secIdx >= len(p.mf.Sections) {
		return nil, false
	}
	if data, ok := p.secData[secIdx]; ok {
		return data, len(data) > 0
	}
	data, err := p.mf.Sections[secIdx].Data()
	if err != nil {
		p.secData[secIdx] = nil
		return nil, false
	}
	p.secData[secIdx] = data
	return data, len(data) > 0
}

func (p *machoOpaqueParser) findSectionForAddr(addr uint64) (int, uint32, bool) {
	for i, sec := range p.mf.Sections {
		if addr >= sec.Addr && addr < sec.Addr+sec.Size {
			return i, uint32(addr - sec.Addr), true
		}
	}
	return -1, 0, false
}

func (p *machoOpaqueParser) readInt32At(secIdx int, off uint32) (int32, bool) {
	data, ok := p.sectionData(secIdx)
	if !ok || uint64(off)+4 > uint64(len(data)) {
		return 0, false
	}
	return int32(binary.LittleEndian.Uint32(data[off : off+4])), true
}

func (p *machoOpaqueParser) readUint64At(secIdx int, off uint32) (uint64, bool) {
	data, ok := p.sectionData(secIdx)
	if !ok || uint64(off)+8 > uint64(len(data)) {
		return 0, false
	}
	return binary.LittleEndian.Uint64(data[off : off+8]), true
}

// resolveRelPtrTarget resolves a 4-byte relative direct pointer stored at (secIdx, off).
// For linked `.dylib` files, this returns section index & offset of fieldAddr + rel32.
// For unlinked `.o` files, this resolves ARM64_RELOC_SUBTRACTOR + ARM64_RELOC_UNSIGNED pairs.
func (p *machoOpaqueParser) resolveRelPtrTarget(secIdx int, off uint32) (targetSec int, targetOff uint32, targetSym string, ok bool) {
	sec := p.mf.Sections[secIdx]
	fieldAddr := sec.Addr + uint64(off)
	rel32, rOK := p.readInt32At(secIdx, off)
	if !rOK {
		return -1, 0, "", false
	}

	if p.isObject {
		if relocs := p.secRelocs[secIdx][off]; len(relocs) > 0 {
			var subSym *macho.Symbol
			var unsSym *macho.Symbol
			var ptrToGOT *macho.Symbol
			for _, r := range relocs {
				if !r.Extern || int(r.Value) >= len(p.syms) {
					continue
				}
				sym := &p.syms[int(r.Value)]
				switch r.Type {
				case arm64RelocSubtractor:
					subSym = sym
				case arm64RelocUnsigned:
					unsSym = sym
				case arm64RelocPointerToGOT:
					ptrToGOT = sym
				}
			}
			if ptrToGOT != nil {
				return -1, 0, canonicalOpaqueSymName(ptrToGOT.Name), true
			}
			if unsSym != nil {
				// Undefined external symbol or l_got.<sym>: return symbol directly.
				if unsSym.Type&0x0e == 0 || strings.HasPrefix(unsSym.Name, "l_got.") {
					return -1, 0, canonicalOpaqueSymName(unsSym.Name), true
				}
				if unsSym.Type&0x0e == 0x0e && unsSym.Sect > 0 && int(unsSym.Sect) <= len(p.mf.Sections) {
					tSecIdx := int(unsSym.Sect) - 1
					tSec := p.mf.Sections[tSecIdx]
					// With SUBTRACTOR+UNSIGNED, raw addend is:
					//   (targetAddr - unsSym.Value) - (fieldAddr - subSym.Value)
					// Rearranging:
					//   targetAddr = unsSym.Value + addend + (fieldAddr - subSym.Value)
					var subBase uint64
					if subSym != nil {
						subBase = subSym.Value
					} else {
						subBase = fieldAddr
					}
					targetAddr := int64(unsSym.Value) + int64(rel32) + (int64(fieldAddr) - int64(subBase))
					if targetAddr >= int64(tSec.Addr) && targetAddr < int64(tSec.Addr+tSec.Size) {
						return tSecIdx, uint32(uint64(targetAddr) - tSec.Addr), canonicalOpaqueSymName(unsSym.Name), true
					}
					// If offset lands at or before section end, try unsSym directly.
					if unsSym.Value >= tSec.Addr && unsSym.Value < tSec.Addr+tSec.Size {
						return tSecIdx, uint32(unsSym.Value - tSec.Addr), canonicalOpaqueSymName(unsSym.Name), true
					}
					return -1, 0, canonicalOpaqueSymName(unsSym.Name), true
				}
			}
		}
	}

	// Linked dylib (or intra-section relative pointer in .o with no reloc).
	targetAddr := int64(fieldAddr) + int64(rel32)
	if targetAddr < 0 {
		return -1, 0, "", false
	}
	uAddr := uint64(targetAddr)
	if sym, found := p.addrToSym[uAddr]; found {
		tSec, tOff, secOK := p.findSectionForAddr(uAddr)
		if secOK {
			return tSec, tOff, canonicalOpaqueSymName(sym), true
		}
		return -1, 0, canonicalOpaqueSymName(sym), true
	}
	tSec, tOff, secOK := p.findSectionForAddr(uAddr)
	if !secOK {
		return -1, 0, "", false
	}
	return tSec, tOff, "", true
}

// resolveIndirectSymRef resolves an indirect symbolic reference (0x02) whose
// 4-byte relative pointer at (secIdx, off) points to a GOT/indirect pointer slot.
func (p *machoOpaqueParser) resolveIndirectSymRef(secIdx int, off uint32) string {
	tSec, tOff, sym, ok := p.resolveRelPtrTarget(secIdx, off)
	if !ok {
		return fmt.Sprintf("unresolved@%d:%d", secIdx, off)
	}
	if p.isObject {
		// In an unlinked .o file, an indirect ref either targets l_got.<sym>
		// (already stripped to <sym> by resolveRelPtrTarget) or a local pointer
		// slot whose ARM64_RELOC_POINTER_TO_GOT / ARM64_RELOC_UNSIGNED reloc
		// names the target symbol.
		if tSec >= 0 {
			if relocs := p.secRelocs[tSec][tOff]; len(relocs) > 0 {
				for _, r := range relocs {
					if r.Extern && int(r.Value) < len(p.syms) &&
						(r.Type == arm64RelocPointerToGOT || r.Type == arm64RelocUnsigned) {
						return canonicalOpaqueSymName(p.syms[int(r.Value)].Name)
					}
				}
			}
		}
		if sym != "" {
			return sym
		}
		return fmt.Sprintf("indirect@%d:%d", tSec, tOff)
	}

	// Linked .dylib: compute the VM address of the GOT/indirect pointer slot.
	if tSec >= 0 {
		slotAddr := p.mf.Sections[tSec].Addr + uint64(tOff)
		if bound, found := p.gotBindings[slotAddr]; found {
			return canonicalOpaqueSymName(bound)
		}
		// Fallback: read the stored pointer value in case the slot is a local rebase.
		if val, vOK := p.readUint64At(tSec, tOff); vOK {
			masked := val & 0x0000ffffffffffff
			if targetSym, found := p.addrToSym[val]; found {
				return canonicalOpaqueSymName(targetSym)
			}
			if targetSym, found := p.addrToSym[masked]; found {
				return canonicalOpaqueSymName(targetSym)
			}
		}
	}
	if sym != "" {
		return sym
	}
	return fmt.Sprintf("indirect@%d:%d", tSec, tOff)
}

// resolveDirectSymRef resolves a direct symbolic reference (0x01) whose 4-byte
// relative pointer at (secIdx, off) points directly to a nominal/protocol descriptor.
func (p *machoOpaqueParser) resolveDirectSymRef(secIdx int, off uint32) string {
	tSec, tOff, sym, ok := p.resolveRelPtrTarget(secIdx, off)
	if !ok {
		return fmt.Sprintf("unresolved@%d:%d", secIdx, off)
	}
	if sym != "" {
		return sym
	}
	if tSec >= 0 {
		targetAddr := p.mf.Sections[tSec].Addr + uint64(tOff)
		if found, has := p.addrToSym[targetAddr]; has {
			return canonicalOpaqueSymName(found)
		}
		return fmt.Sprintf("%s,%s+0x%x", p.mf.Sections[tSec].Seg, p.mf.Sections[tSec].Name, tOff)
	}
	return fmt.Sprintf("direct@%d:%d", tSec, tOff)
}

// parseOpaqueTypeDescriptor parses a Swift 5 TargetOpaqueTypeDescriptor at
// (secIdx, off) and returns the canonical underlying type signature string.
func (p *machoOpaqueParser) parseOpaqueTypeDescriptor(secIdx int, off uint32) (string, bool) {
	data, ok := p.sectionData(secIdx)
	if !ok || uint64(off)+8 > uint64(len(data)) {
		return "", false
	}

	flags := binary.LittleEndian.Uint32(data[off : off+4])
	kind := flags & 0x1F
	if kind != 4 { // ContextDescriptorKind::OpaqueType == 4
		return "", false
	}
	isGeneric := (flags & 0x80) != 0
	trailingCount := (flags >> 16) & 0xFFFF

	cursor := uint64(off) + 8 // skip Flags (4) + Parent (4)
	if isGeneric {
		if cursor+8 > uint64(len(data)) {
			return "", false
		}
		numParams := binary.LittleEndian.Uint16(data[cursor : cursor+2])
		numRequirements := binary.LittleEndian.Uint16(data[cursor+2 : cursor+4])
		cursor += 8 // NumParams, NumRequirements, NumKeyArguments, NumExtraArguments
		paramsPadded := (uint64(numParams) + 3) &^ 3
		cursor += paramsPadded
		cursor += uint64(numRequirements) * 12
	}

	if trailingCount == 0 {
		return "", true
	}

	parts := make([]string, 0, trailingCount)
	for i := uint32(0); i < trailingCount; i++ {
		if cursor+4 > uint64(len(data)) {
			return "", false
		}
		tSec, tOff, _, rOK := p.resolveRelPtrTarget(secIdx, uint32(cursor))
		if !rOK || tSec < 0 {
			return "", false
		}
		// Skip Swift witness-table accessor trailing entries (0xff 0x09 <rel32>)
		// which point to linker-stripped `l_get_witness_table ...` thunks in
		// __TEXT,__text and therefore have no symbol name in linked .dylibs.
		if tData, tdOK := p.sectionData(tSec); tdOK && uint64(tOff)+2 <= uint64(len(tData)) && tData[tOff] == 0xff && tData[tOff+1] == 0x09 {
			cursor += 4
			continue
		}
		decoded, dOK := p.decodeTypeRef(tSec, tOff)
		if !dOK {
			return "", false
		}
		parts = append(parts, decoded)
		cursor += 4
	}
	return strings.Join(parts, "|"), true
}

// decodeTypeRef decodes a null-terminated mangled Swift type reference string
// in `__TEXT,__swift5_typeref`, resolving symbolic references to symbol names.
func (p *machoOpaqueParser) decodeTypeRef(secIdx int, startOff uint32) (string, bool) {
	data, ok := p.sectionData(secIdx)
	if !ok || uint64(startOff) >= uint64(len(data)) {
		return "", false
	}
	var b strings.Builder
	i := uint64(startOff)
	n := uint64(len(data))
	for i < n {
		c := data[i]
		if c == 0x00 {
			return b.String(), true
		}
		switch {
		case c == 0x01:
			// Direct symbolic reference: 4-byte relative pointer follows.
			if i+5 > n {
				return "", false
			}
			sym := p.resolveDirectSymRef(secIdx, uint32(i+1))
			fmt.Fprintf(&b, "<sym:%s>", sym)
			i += 5
		case c == 0x02:
			// Indirect symbolic reference: 4-byte relative pointer to GOT slot follows.
			if i+5 > n {
				return "", false
			}
			sym := p.resolveIndirectSymRef(secIdx, uint32(i+1))
			fmt.Fprintf(&b, "<ind:%s>", sym)
			i += 5
		case c >= 0x09 && c <= 0x17:
			// 4-byte extended symbolic reference (direct relative pointer).
			if i+5 > n {
				return "", false
			}
			sym := p.resolveDirectSymRef(secIdx, uint32(i+1))
			fmt.Fprintf(&b, "<ext4:0x%02x:%s>", c, sym)
			i += 5
		case c >= 0x18 && c <= 0x1f:
			// 8-byte extended symbolic reference.
			if i+9 > n {
				return "", false
			}
			sym := p.resolveDirectSymRef(secIdx, uint32(i+1))
			fmt.Fprintf(&b, "<ext8:0x%02x:%s>", c, sym)
			i += 9
		case c >= 0x20 && c <= 0x7e:
			b.WriteByte(c)
			i++
		default:
			fmt.Fprintf(&b, "\\x%02x", c)
			i++
		}
	}
	return b.String(), true
}

func (p *machoOpaqueParser) readLoadCommandBytes(cmdID uint32) ([]byte, bool) {
	for _, load := range p.mf.Loads {
		raw := load.Raw()
		if len(raw) < 16 {
			continue
		}
		cmd := binary.LittleEndian.Uint32(raw[0:4])
		if cmd == cmdID {
			return raw, true
		}
	}
	return nil, false
}

func (p *machoOpaqueParser) readFileRange(off, size uint32) ([]byte, bool) {
	if size == 0 {
		return nil, false
	}
	buf := make([]byte, size)
	n, err := p.rawFile.ReadAt(buf, int64(off))
	if err != nil && err != io.EOF {
		return nil, false
	}
	return buf[:n], true
}

func (p *machoOpaqueParser) segments() []*macho.Segment {
	var segs []*macho.Segment
	for _, load := range p.mf.Loads {
		if seg, ok := load.(*macho.Segment); ok && seg != nil {
			segs = append(segs, seg)
		}
	}
	return segs
}

// parseChainedFixups parses LC_DYLD_CHAINED_FIXUPS to populate gotBindings
// mapping GOT/data slot VM addresses to imported symbol names.
func (p *machoOpaqueParser) parseChainedFixups() {
	raw, ok := p.readLoadCommandBytes(machoLCChainedFixups)
	if !ok || len(raw) < 16 {
		return
	}
	dataOff := binary.LittleEndian.Uint32(raw[8:12])
	dataSize := binary.LittleEndian.Uint32(raw[12:16])
	buf, ok := p.readFileRange(dataOff, dataSize)
	if !ok || len(buf) < 28 {
		return
	}

	startsOff := binary.LittleEndian.Uint32(buf[4:8])
	importsOff := binary.LittleEndian.Uint32(buf[8:12])
	symbolsOff := binary.LittleEndian.Uint32(buf[12:16])
	importsCount := binary.LittleEndian.Uint32(buf[16:20])
	importsFormat := binary.LittleEndian.Uint32(buf[20:24])

	imports := make([]string, importsCount)
	for i := uint32(0); i < importsCount; i++ {
		var nameOff uint32
		switch importsFormat {
		case dyldChainedImport:
			pos := uint64(importsOff) + uint64(i)*4
			if pos+4 > uint64(len(buf)) {
				continue
			}
			val := binary.LittleEndian.Uint32(buf[pos : pos+4])
			nameOff = val >> 9
		case dyldChainedImportAddend:
			pos := uint64(importsOff) + uint64(i)*8
			if pos+8 > uint64(len(buf)) {
				continue
			}
			val := binary.LittleEndian.Uint32(buf[pos : pos+4])
			nameOff = val >> 9
		case dyldChainedImportAddend64:
			pos := uint64(importsOff) + uint64(i)*16
			if pos+16 > uint64(len(buf)) {
				continue
			}
			val := binary.LittleEndian.Uint64(buf[pos : pos+8])
			nameOff = uint32((val >> 32) & 0xffffffff)
		default:
			continue
		}
		strPos := uint64(symbolsOff) + uint64(nameOff)
		if strPos >= uint64(len(buf)) {
			continue
		}
		end := bytes.IndexByte(buf[strPos:], 0)
		if end >= 0 {
			imports[i] = string(buf[strPos : strPos+uint64(end)])
		} else {
			imports[i] = string(buf[strPos:])
		}
	}

	if uint64(startsOff)+4 > uint64(len(buf)) {
		return
	}
	segCount := binary.LittleEndian.Uint32(buf[startsOff : startsOff+4])
	if uint64(startsOff)+4+uint64(segCount)*4 > uint64(len(buf)) {
		return
	}

	// Collect VM base addresses of non-zero __TEXT segment (preferred base).
	var imageBase uint64
	for _, seg := range p.segments() {
		if seg.Name == "__TEXT" {
			imageBase = seg.Addr
			break
		}
	}

	for s := uint32(0); s < segCount; s++ {
		relSegOff := binary.LittleEndian.Uint32(buf[startsOff+4+s*4 : startsOff+8+s*4])
		if relSegOff == 0 {
			continue
		}
		segInfoOff := uint64(startsOff) + uint64(relSegOff)
		if segInfoOff+22 > uint64(len(buf)) {
			continue
		}
		pageSize := uint64(binary.LittleEndian.Uint16(buf[segInfoOff+4 : segInfoOff+6]))
		pointerFormat := binary.LittleEndian.Uint16(buf[segInfoOff+6 : segInfoOff+8])
		segmentOffset := binary.LittleEndian.Uint64(buf[segInfoOff+8 : segInfoOff+16])
		pageCount := binary.LittleEndian.Uint16(buf[segInfoOff+20 : segInfoOff+22])
		if uint64(pageCount)*2+segInfoOff+22 > uint64(len(buf)) {
			continue
		}

		stride := uint64(4)
		switch pointerFormat {
		case dyldChainedPtrARM64E, dyldChainedPtrARM64EUserland, dyldChainedPtrARM64EUserland24, dyldChainedPtrARM64EKernel:
			stride = 8
		case dyldChainedPtr64, dyldChainedPtr64Offset, dyldChainedPtr64KernelCache:
			stride = 4
		case dyldChainedPtr32, dyldChainedPtr32Cache, dyldChainedPtr32Firmware:
			stride = 4
		}

		for pg := uint16(0); pg < pageCount; pg++ {
			pageStart := binary.LittleEndian.Uint16(buf[segInfoOff+22+uint64(pg)*2 : segInfoOff+24+uint64(pg)*2])
			if pageStart == 0xFFFF { // DYLD_CHAINED_PTR_START_NONE
				continue
			}
			curFileOff := segmentOffset + uint64(pg)*pageSize + uint64(pageStart)
			for steps := 0; steps < 65536; steps++ {
				var rawPtr uint64
				var rErr error
				if pointerFormat == dyldChainedPtr32 || pointerFormat == dyldChainedPtr32Cache || pointerFormat == dyldChainedPtr32Firmware {
					var b4 [4]byte
					_, rErr = p.rawFile.ReadAt(b4[:], int64(curFileOff))
					rawPtr = uint64(binary.LittleEndian.Uint32(b4[:]))
				} else {
					var b8 [8]byte
					_, rErr = p.rawFile.ReadAt(b8[:], int64(curFileOff))
					rawPtr = binary.LittleEndian.Uint64(b8[:])
				}
				if rErr != nil {
					break
				}

				vmAddr := p.fileOffsetToVMAddr(curFileOff)
				if vmAddr == 0 && imageBase != 0 {
					vmAddr = imageBase + curFileOff
				}

				isBind, ordinal, next := decodeChainedPtr(pointerFormat, rawPtr)
				if isBind && ordinal < uint32(len(imports)) && imports[ordinal] != "" && vmAddr != 0 {
					p.gotBindings[vmAddr] = imports[ordinal]
				}
				if next == 0 {
					break
				}
				curFileOff += next * stride
			}
		}
	}
}

func decodeChainedPtr(format uint16, raw uint64) (isBind bool, ordinal uint32, next uint64) {
	switch format {
	case dyldChainedPtrARM64E, dyldChainedPtrARM64EUserland, dyldChainedPtrARM64EUserland24, dyldChainedPtrARM64EKernel:
		// bit 63 = auth, bit 62 = bind, bits 51..61 = next (11 bits)
		bind := (raw >> 62) & 1
		next = (raw >> 51) & 0x7ff
		if bind == 1 {
			if format == dyldChainedPtrARM64EUserland24 {
				ordinal = uint32(raw & 0xffffff)
			} else {
				ordinal = uint32(raw & 0xffff)
			}
			return true, ordinal, next
		}
		return false, 0, next
	case dyldChainedPtr64, dyldChainedPtr64Offset:
		// bit 63 = bind, bits 51..62 = next (12 bits), bits 0..23 = ordinal
		bind := (raw >> 63) & 1
		next = (raw >> 51) & 0xfff
		if bind == 1 {
			ordinal = uint32(raw & 0xffffff)
			return true, ordinal, next
		}
		return false, 0, next
	case dyldChainedPtr64KernelCache:
		next = (raw >> 51) & 0xfff
		return false, 0, next
	case dyldChainedPtr32:
		// bit 31 = bind, bits 26..30 = next (5 bits), bits 0..19 = ordinal
		bind := (raw >> 31) & 1
		next = (raw >> 26) & 0x1f
		if bind == 1 {
			ordinal = uint32(raw & 0xfffff)
			return true, ordinal, next
		}
		return false, 0, next
	default:
		return false, 0, 0
	}
}

func (p *machoOpaqueParser) fileOffsetToVMAddr(fileOff uint64) uint64 {
	for _, seg := range p.segments() {
		if seg.Filesz == 0 {
			continue
		}
		if fileOff >= seg.Offset && fileOff < seg.Offset+seg.Filesz {
			return seg.Addr + (fileOff - seg.Offset)
		}
	}
	return 0
}

// parseDyldInfoBindings parses LC_DYLD_INFO / LC_DYLD_INFO_ONLY bind, weak_bind,
// and lazy_bind streams for older Mach-O dylibs that do not use chained fixups.
func (p *machoOpaqueParser) parseDyldInfoBindings() {
	raw, ok := p.readLoadCommandBytes(machoLCDyldInfoOnly)
	if !ok {
		raw, ok = p.readLoadCommandBytes(machoLCDyldInfo)
	}
	if !ok || len(raw) < 48 {
		return
	}
	// Layout after cmd(4)+cmdsize(4)+rebase(8):
	// bind_off(16), bind_size(20), weak_bind_off(24), weak_bind_size(28),
	// lazy_bind_off(32), lazy_bind_size(36)
	streams := [][2]uint32{
		{binary.LittleEndian.Uint32(raw[16:20]), binary.LittleEndian.Uint32(raw[20:24])},
		{binary.LittleEndian.Uint32(raw[24:28]), binary.LittleEndian.Uint32(raw[28:32])},
		{binary.LittleEndian.Uint32(raw[32:36]), binary.LittleEndian.Uint32(raw[36:40])},
	}
	segs := p.segments()
	for _, st := range streams {
		off, size := st[0], st[1]
		if off == 0 || size == 0 {
			continue
		}
		code, rOK := p.readFileRange(off, size)
		if !rOK {
			continue
		}
		p.execBindOpcodes(code, segs)
	}
}

func (p *machoOpaqueParser) execBindOpcodes(code []byte, segs []*macho.Segment) {
	var segIdx int
	var segOffset uint64
	var symName string
	ptrSize := uint64(8)
	if p.mf.Cpu == macho.Cpu386 || p.mf.Cpu == macho.CpuArm {
		ptrSize = 4
	}
	record := func() {
		if symName == "" || segIdx < 0 || segIdx >= len(segs) {
			return
		}
		addr := segs[segIdx].Addr + segOffset
		p.gotBindings[addr] = symName
	}

	i := 0
	for i < len(code) {
		op := code[i]
		i++
		opcode := op & 0xF0
		imm := op & 0x0F
		switch opcode {
		case bindOpcodeDone:
			return
		case bindOpcodeSetDylibOrdinalImm, bindOpcodeSetDylibSpecialImm, bindOpcodeSetTypeImm:
			// nothing needed
		case bindOpcodeSetDylibOrdinalULEB:
			_, n := readULEB128(code[i:])
			i += n
		case bindOpcodeSetSymbolTrailingFlagsImm:
			end := bytes.IndexByte(code[i:], 0)
			if end < 0 {
				return
			}
			symName = string(code[i : i+end])
			i += end + 1
		case bindOpcodeSetAddendSLEB:
			_, n := readSLEB128(code[i:])
			i += n
		case bindOpcodeSetSegmentAndOffsetULEB:
			segIdx = int(imm)
			v, n := readULEB128(code[i:])
			i += n
			segOffset = v
		case bindOpcodeAddAddrULEB:
			v, n := readULEB128(code[i:])
			i += n
			segOffset += v
		case bindOpcodeDoBind:
			record()
			segOffset += ptrSize
		case bindOpcodeDoBindAddAddrULEB:
			record()
			v, n := readULEB128(code[i:])
			i += n
			segOffset += ptrSize + v
		case bindOpcodeDoBindAddAddrImmScaled:
			record()
			segOffset += ptrSize + uint64(imm)*ptrSize
		case bindOpcodeDoBindULEBTimesSkippingULEB:
			count, n1 := readULEB128(code[i:])
			i += n1
			skip, n2 := readULEB128(code[i:])
			i += n2
			for c := uint64(0); c < count; c++ {
				record()
				segOffset += ptrSize + skip
			}
		case bindOpcodeThreaded:
			if imm == bindSubopcodeThreadedSetBindOrdinalSize {
				_, n := readULEB128(code[i:])
				i += n
			} else if imm == bindSubopcodeThreadedApply {
				// unsupported / ignored
			}
		}
	}
}

func readULEB128(b []byte) (uint64, int) {
	var result uint64
	var shift uint
	for i, c := range b {
		result |= uint64(c&0x7f) << shift
		if c&0x80 == 0 {
			return result, i + 1
		}
		shift += 7
	}
	return result, len(b)
}

func readSLEB128(b []byte) (int64, int) {
	var result int64
	var shift uint
	var c byte
	var i int
	for i, c = range b {
		result |= int64(c&0x7f) << shift
		shift += 7
		if c&0x80 == 0 {
			break
		}
	}
	if shift < 64 && (c&0x40) != 0 {
		result |= -(1 << shift)
	}
	return result, i + 1
}
