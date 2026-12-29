package main

import (
	"bytes"
	"errors"
	"flag"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

const residentBodyPieceList = -1

const residentBodyPieceMeaning = "This excerpt is not the complete body and does not inherit its original verdict. It was not run automatically, and extraction does not create a confidentiality boundary. Use only if authorized to read the whole body."

var (
	errResidentBodyPieceUsage   = errors.New("Use --piece only with resident extract --id <task-id> --kind body. For list, --ref is optional and --out is not allowed. For a positive index, supply the full body SHA-256 in --ref and a new file in --out. Do not mix with other options")
	errResidentBodyPieceFence   = errors.New("The body contains an ambiguous or unclosed fence; no pieces listed or saved")
	errResidentBodyPieceMissing = errors.New("This body has no nonempty piece at that index. Use --piece=list to inspect this version first")
	errResidentBodyPieceOutput  = errors.New("No excerpt saved. --out must name a file that does not yet exist in an existing directory")
)

func isResidentBodyPieceFlag(arg string) bool {
	name, _, _ := strings.Cut(arg, "=")
	return name == "--piece" || name == "-piece"
}

func registerResidentBodyPieceFlag(f *flag.FlagSet, selection *int) {
	f.Func("piece", "Body only: list shows section coordinates without --out; a positive index requires --ref <full-body-sha256> and --out <new-file>", func(value string) error {
		if value == "list" {
			*selection = residentBodyPieceList
			return nil
		}
		number, err := strconv.Atoi(value)
		if err != nil || number < 1 || strconv.Itoa(number) != value {
			return errResidentBodyPieceUsage
		}
		*selection = number
		return nil
	})
}

func validateResidentBodyPieceFlags(f *flag.FlagSet, args []string, o residentOptions) error {
	if o.bodyPiece == 0 || strings.TrimSpace(o.id) == "" || o.kind != "body" || validateResidentPickFlags(f, args) != nil {
		return errResidentBodyPieceUsage
	}
	validRef := rules.ValidRef(oh.Ref(o.ref))
	if o.bodyPiece == residentBodyPieceList {
		if o.out != "" || !(o.ref == "" && f.NFlag() == 3 || validRef && f.NFlag() == 4) {
			return errResidentBodyPieceUsage
		}
	} else if !validRef || o.out == "" || f.NFlag() != 5 {
		return errResidentBodyPieceUsage
	}
	return nil
}

type residentBodyPiece struct {
	Number int                    `json:"number"`
	Kind   string                 `json:"kind"`
	Range  residentReferenceRange `json:"sourceByteRange"`
	Bytes  int                    `json:"bytes"`
}

type residentBodyPieceIndex struct {
	SourceSHA256 oh.Ref              `json:"sourceSha256"`
	Pieces       []residentBodyPiece `json:"pieces"`
}

type residentBodyPieceReceipt struct {
	residentBodyPiece
	SourceSHA256 oh.Ref `json:"sourceSha256"`
	SHA256       oh.Ref `json:"sha256"`
	File         string `json:"file"`
	Meaning      string `json:"meaning"`
}

func (cmd command) writeResidentBodyPiece(o residentOptions, source oh.Ref, raw []byte) error {
	pieces, err := residentBodyPieces(raw)
	if err != nil {
		return err
	}
	if o.bodyPiece == residentBodyPieceList {
		return cmd.write(residentBodyPieceIndex{SourceSHA256: source, Pieces: pieces})
	}
	if o.bodyPiece > len(pieces) {
		return errResidentBodyPieceMissing
	}
	piece := pieces[o.bodyPiece-1]
	part := raw[piece.Range.Start:piece.Range.End]
	if err := saveResidentBytes(o.out, part); err != nil {
		return errResidentBodyPieceOutput
	}
	return cmd.write(residentBodyPieceReceipt{
		residentBodyPiece: piece, SourceSHA256: source, SHA256: oh.BytesDigest(part),
		File: o.out, Meaning: residentBodyPieceMeaning,
	})
}

// Only top-level delimiters are interpreted. The line used to recognize each
// delimiter is disposable; all reported offsets are into the unmodified body.
func residentBodyPieces(raw []byte) ([]residentBodyPiece, error) {
	pieces := make([]residentBodyPiece, 0)
	appendPiece := func(kind string, start, end int) {
		if len(bytes.TrimSpace(raw[start:end])) == 0 {
			return
		}
		pieces = append(pieces, residentBodyPiece{
			Number: len(pieces) + 1, Kind: kind, Bytes: end - start,
			Range: residentReferenceRange{Start: start, End: end},
		})
	}
	contentStart, fenceWidth := 0, 0
	var fenceMarker byte
	for start := 0; start < len(raw); {
		line, _, newline := bytes.Cut(raw[start:], []byte{'\n'})
		next := start + len(line)
		if newline {
			next++
			line = bytes.TrimSuffix(line, []byte{'\r'})
		}
		line = bytes.TrimRight(line, " \t")
		width := residentBodyFenceWidth(line)
		switch {
		case fenceWidth != 0:
			if width >= fenceWidth && width == len(line) && line[0] == fenceMarker {
				appendPiece("code", contentStart, start)
				fenceWidth = 0
				contentStart = next
			}
		case width != 0:
			if line[0] == '`' && bytes.IndexByte(line[width:], '`') >= 0 {
				return nil, errResidentBodyPieceFence
			}
			appendPiece("text", contentStart, start)
			fenceWidth, fenceMarker = width, line[0]
			contentStart = next
		case residentBodyFold(line):
			appendPiece("text", contentStart, start)
			contentStart = next
		}
		start = next
	}
	if fenceWidth != 0 {
		return nil, errResidentBodyPieceFence
	}
	if contentStart != 0 {
		appendPiece("text", contentStart, len(raw))
	}
	return pieces, nil
}

func residentBodyFenceWidth(line []byte) int {
	if len(line) < 3 || line[0] != '`' && line[0] != '~' {
		return 0
	}
	width := 1
	for width < len(line) && line[width] == line[0] {
		width++
	}
	if width < 3 {
		return 0
	}
	return width
}

func residentBodyFold(line []byte) bool {
	box := []byte("───")
	if bytes.HasPrefix(line, box) && bytes.HasSuffix(line, box) {
		return true
	}
	if len(line) < 3 || line[0] != '-' && line[0] != '*' && line[0] != '_' {
		return false
	}
	mark := line[0]
	count := 0
	for _, ch := range line {
		switch ch {
		case mark:
			count++
		case ' ', '\t':
		default:
			return false
		}
	}
	return count >= 3
}
