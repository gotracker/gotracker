package vst

import (
	"context"
	"crypto/sha256"
	"debug/pe"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type Approval struct {
	Path                   string
	SHA256                 string
	ID, Shell              uint32
	Proxy, Offline, Editor bool
}

type Candidate struct {
	Path, SHA256, Problem string
}

type Metadata struct {
	Candidate
	ID                          uint32
	Children                    map[uint32]string
	Inputs, Outputs, Parameters int32
	Editor, Instrument          bool
}

func inspect(path string) (Candidate, error) {
	full, err := filepath.Abs(path)
	if err != nil {
		return Candidate{}, err
	}

	resolved, err := filepath.EvalSymlinks(full)
	if err != nil {
		return Candidate{}, err
	}

	info, err := os.Stat(resolved)
	if err != nil {
		return Candidate{}, err
	}

	if !info.Mode().IsRegular() || !strings.EqualFold(filepath.Ext(resolved), ".dll") {
		return Candidate{}, errors.New("expected a regular DLL file")
	}

	file, err := os.Open(resolved)
	if err != nil {
		return Candidate{}, err
	}

	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return Candidate{}, err
	}

	candidate := Candidate{
		Path:   resolved,
		SHA256: fmt.Sprintf("%x", hash.Sum(nil)),
	}

	if err := checkDLL(resolved); err != nil {
		candidate.Problem = err.Error()
	}

	return candidate, nil
}

func Scan(roots []string) ([]Candidate, error) {
	results := make([]Candidate, 0)
	seen := map[string]bool{}
	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil {
			return nil, err
		}

		if !info.IsDir() {
			return nil, fmt.Errorf("not a directory: %s",
				root)
		}

		err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}

			if !entry.Type().IsRegular() || !strings.EqualFold(filepath.Ext(path), ".dll") {
				return nil
			}

			candidate, err := inspect(path)
			if err != nil {
				return err
			}

			if !seen[candidate.Path] {
				results = append(results, candidate)
				seen[candidate.Path] = true
			}

			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	return results, nil
}

func (approval Approval) verify() (Candidate, error) {
	candidate, err := inspect(approval.Path)
	if err != nil {
		return Candidate{}, err
	}

	if candidate.Path != approval.Path || candidate.SHA256 != approval.SHA256 {
		return Candidate{}, errors.New("plugin changed or moved; scan and approve again")
	}

	if candidate.Problem != "" {
		return Candidate{}, errors.New(candidate.Problem)
	}

	return candidate, nil
}

var probe func(candidate Candidate) (Metadata, error)

func ProbeWorker(path, fingerprint string) (Metadata, error) {
	candidate, err := (Approval{Path: path, SHA256: fingerprint}).verify()
	if err != nil {
		return Metadata{}, err
	}

	if probe == nil {
		return Metadata{}, errVST2Unavailable
	}

	return probe(candidate)
}

type probeOutput []byte

func (buffer *probeOutput) Write(data []byte) (int, error) {
	if len(*buffer)+len(data) > 1<<20 {
		return 0, errors.New("excessive probe output")
	}

	*buffer = append(*buffer, data...)
	return len(data), nil
}

func Probe(ctx context.Context, path string) (Metadata, error) {
	if probe == nil {
		return Metadata{}, errVST2Unavailable
	}

	candidate, err := inspect(path)
	if err != nil {
		return Metadata{}, err
	}

	if candidate.Problem != "" {
		return Metadata{}, errors.New(candidate.Problem)
	}

	exe, err := os.Executable()
	if err != nil {
		return Metadata{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "plugins", "probe-worker", candidate.Path, candidate.SHA256, "--allow-execution")
	cmd.WaitDelay = time.Second
	var data probeOutput
	var diagnostics probeDiagnostics
	cmd.Stdout = &data
	cmd.Stderr = &diagnostics
	if err := errors.Join(cmd.Run(), ctx.Err()); err != nil {
		detail, _, _ := strings.Cut(string(diagnostics), "\nUsage:")
		if detail = strings.TrimSpace(detail); detail != "" {
			return Metadata{}, fmt.Errorf("plugin probe failed: %w: %s",
				err,
				strings.TrimPrefix(detail, "Error: "))
		}

		return Metadata{}, fmt.Errorf("plugin probe failed: %w",
			err)
	}

	var result Metadata
	if err := json.Unmarshal(data, &result); err != nil {
		return Metadata{}, err
	}

	if result.Candidate != candidate {
		return Metadata{}, errors.New("probe identity mismatch")
	}

	return result, nil
}

func VerifyDLL(path, fingerprint string) error {
	_, err := (Approval{Path: path, SHA256: fingerprint}).verify()
	return err
}

func checkDLL(path string) error {
	file, err := pe.Open(path)
	if err != nil {
		return err
	}

	defer file.Close()
	if file.Characteristics&pe.IMAGE_FILE_DLL == 0 {
		return errors.New("not a Windows DLL")
	}

	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" || file.Machine != pe.IMAGE_FILE_MACHINE_AMD64 {
		return fmt.Errorf("unsupported DLL machine %#x for %s/%s: use a Windows amd64 VST2 plugin or approved matching bridge",
			file.Machine,
			runtime.GOOS,
			runtime.GOARCH)
	}

	return nil
}
