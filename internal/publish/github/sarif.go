package github

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	gogithub "github.com/google/go-github/v93/github"
)

// SARIFUploadOptions controls one code-scanning upload.
type SARIFUploadOptions struct {
	Target     Target
	Mode       string // auto|never|always
	Ref        string
	Version    string
	APIBaseURL string
	StartedAt  time.Time
}

// SARIFUploadResult describes whether SARIF was uploaded or intentionally skipped.
type SARIFUploadResult struct {
	Uploaded bool
	Skipped  bool
	Reason   string
	ID       string
	URL      string
}

// UploadSARIF uploads normalized SARIF to GitHub code scanning. Eligibility
// is tier-gated: public repos are eligible; private repos need Advanced
// Security enabled. Mode "always" bypasses detection and lets GitHub decide.
func UploadSARIF(ctx context.Context, sarifJSON []byte, opts SARIFUploadOptions) (SARIFUploadResult, error) {
	mode := strings.ToLower(firstNonEmpty(opts.Mode, "auto"))
	if mode == "never" {
		return SARIFUploadResult{Skipped: true, Reason: "sarif_upload=never"}, nil
	}
	if mode != "auto" && mode != "always" {
		return SARIFUploadResult{}, fmt.Errorf("sarif upload mode %q invalid — use auto|never|always", opts.Mode)
	}
	if len(sarifJSON) == 0 {
		return SARIFUploadResult{}, errors.New("sarif upload: empty SARIF document")
	}
	if err := validateSARIFTarget(opts.Target); err != nil {
		return SARIFUploadResult{}, err
	}

	client, err := NewClient(opts.Target.Token, firstNonEmpty(opts.Version, "dev"), opts.APIBaseURL)
	if err != nil {
		return SARIFUploadResult{}, err
	}
	if mode == "auto" {
		eligible, reason, err := CheckSARIFEligibility(ctx, client, opts.Target)
		if err != nil {
			return SARIFUploadResult{}, err
		}
		if !eligible {
			return SARIFUploadResult{Skipped: true, Reason: reason}, nil
		}
	}

	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	if _, err := gz.Write(sarifJSON); err != nil {
		return SARIFUploadResult{}, err
	}
	if err := gz.Close(); err != nil {
		return SARIFUploadResult{}, err
	}

	ref := opts.Ref
	if ref == "" {
		// A pull_request workflow's GITHUB_REF is the ephemeral merge ref,
		// while codetective scans the PR head commit. Use the matching head ref.
		if opts.Target.PR > 0 {
			ref = fmt.Sprintf("refs/pull/%d/head", opts.Target.PR)
		} else {
			ref = opts.Target.Ref
		}
	}
	if ref == "" {
		return SARIFUploadResult{}, errors.New("sarif upload ref missing: set GITHUB_REF or run in a pull-request CI context")
	}
	started := opts.StartedAt
	if started.IsZero() {
		started = time.Now().UTC()
	}
	toolName := "codetective"
	analysis := gogithub.SarifAnalysis{
		CommitSHA: opts.Target.CommitSHA,
		Ref:       ref,
		Sarif:     base64.StdEncoding.EncodeToString(compressed.Bytes()),
		StartedAt: &gogithub.Timestamp{Time: started},
		ToolName:  &toolName,
	}
	uploaded, _, err := client.CodeScanning.UploadSarif(ctx, opts.Target.Owner, opts.Target.Repo, analysis)
	if err != nil {
		return SARIFUploadResult{}, err
	}
	return SARIFUploadResult{Uploaded: true, ID: uploaded.GetID(), URL: uploaded.GetURL()}, nil
}

func validateSARIFTarget(t Target) error {
	if t.Token == "" {
		return errors.New("github token missing: set GITHUB_TOKEN or pass --token")
	}
	if t.Owner == "" || t.Repo == "" {
		return errors.New("github repository missing: pass --repo owner/name or set GITHUB_REPOSITORY")
	}
	if t.CommitSHA == "" {
		return errors.New("commit SHA missing for SARIF upload")
	}
	return nil
}

// CheckSARIFEligibility reports whether code-scanning upload should be attempted.
func CheckSARIFEligibility(ctx context.Context, client *gogithub.Client, target Target) (bool, string, error) {
	repo, _, err := client.Repositories.Get(ctx, target.Owner, target.Repo)
	if err != nil {
		return false, "", err
	}
	if !repo.GetPrivate() {
		return true, "public repository", nil
	}
	status := ""
	if sa := repo.GetSecurityAndAnalysis(); sa != nil {
		if as := sa.GetAdvancedSecurity(); as != nil {
			status = strings.ToLower(as.GetStatus())
		}
	}
	if status == "enabled" {
		return true, "private repository with Advanced Security enabled", nil
	}
	return false, "private repository without GitHub Advanced Security", nil
}
