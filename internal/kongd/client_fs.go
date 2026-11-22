package kongd

import (
	"context"
	"encoding/base64"
	"fmt"
)

func (c *Client) FSList(ctx context.Context, in FSListInput) (FSListOutput, error) {
	var out FSListOutput
	_, err := c.Call(ctx, "fs.list", in, &out)
	return out, err
}

func (c *Client) FSMkdir(ctx context.Context, dirPath string) (string, error) {
	var out struct {
		Path string `json:"path"`
	}
	_, err := c.Call(ctx, "fs.mkdir", FSMkdirInput{Path: dirPath}, &out)
	return out.Path, err
}

func (c *Client) FSStat(ctx context.Context, path string) (FSStatOutput, error) {
	var out FSStatOutput
	_, err := c.Call(ctx, "fs.stat", FSStatInput{Path: path}, &out)
	return out, err
}

func (c *Client) FSRead(ctx context.Context, in FSReadInput) (FSReadOutput, error) {
	var out FSReadOutput
	_, err := c.Call(ctx, "fs.read", in, &out)
	return out, err
}

func (c *Client) FSGitInfo(ctx context.Context, path string) (FSGitInfoOutput, error) {
	var out FSGitInfoOutput
	_, err := c.Call(ctx, "fs.git_info", FSGitInfoInput{Path: path}, &out)
	return out, err
}

func (c *Client) FSGitDiff(ctx context.Context, in FSGitDiffInput) (FSGitDiffOutput, error) {
	var out FSGitDiffOutput
	_, err := c.Call(ctx, "fs.git_diff", in, &out)
	return out, err
}

func (c *Client) FSGitSummary(ctx context.Context, in FSGitSummaryInput) (FSGitSummaryOutput, error) {
	var out FSGitSummaryOutput
	_, err := c.Call(ctx, "fs.git_summary", in, &out)
	return out, err
}

func (c *Client) FSGitBranches(ctx context.Context, path string) (FSGitBranchesOutput, error) {
	var out FSGitBranchesOutput
	_, err := c.Call(ctx, "fs.git_branches", FSGitBranchesInput{Path: path}, &out)
	return out, err
}

func (c *Client) FSGitCheckout(ctx context.Context, in FSGitCheckoutInput) (FSGitCheckoutOutput, error) {
	var out FSGitCheckoutOutput
	_, err := c.Call(ctx, "fs.git_checkout", in, &out)
	return out, err
}

func (c *Client) FSGitAction(ctx context.Context, in FSGitActionInput) (FSGitActionOutput, error) {
	var out FSGitActionOutput
	_, err := c.Call(ctx, "fs.git_action", in, &out)
	return out, err
}

func (c *Client) FSGitPullRequests(ctx context.Context, path string) (FSGitPullRequestsOutput, error) {
	var out FSGitPullRequestsOutput
	_, err := c.Call(ctx, "fs.git_prs", FSGitPullRequestsInput{Path: path}, &out)
	return out, err
}

// UploadAttachmentBytes streams `data` in <=512 KiB chunks to `<StateDir>/uploads/` on the target server
// and returns the remote absolute file path.
func (c *Client) UploadAttachmentBytes(ctx context.Context, filename, mime string, data []byte) (string, error) {
	if int64(len(data)) > maxUploadTotalBytes {
		return "", fmt.Errorf("attachment exceeds %d MiB limit", maxUploadTotalBytes>>20)
	}
	if len(data) == 0 {
		var out FSUploadAttachmentOutput
		_, err := c.Call(ctx, "fs.upload_attachment", FSUploadAttachmentInput{
			Filename: filename,
			Mime:     mime,
			Offset:   0,
			EOF:      true,
		}, &out)
		return out.Path, err
	}
	var uploadID, remotePath string
	for off := 0; off < len(data); off += maxUploadChunkBytes {
		end := off + maxUploadChunkBytes
		if end > len(data) {
			end = len(data)
		}
		eof := end == len(data)
		var out FSUploadAttachmentOutput
		_, err := c.Call(ctx, "fs.upload_attachment", FSUploadAttachmentInput{
			UploadID: uploadID,
			Filename: filename,
			Mime:     mime,
			Offset:   int64(off),
			EOF:      eof,
			DataB64:  base64.StdEncoding.EncodeToString(data[off:end]),
		}, &out)
		if err != nil {
			return "", err
		}
		uploadID = out.UploadID
		remotePath = out.Path
	}
	return remotePath, nil
}
