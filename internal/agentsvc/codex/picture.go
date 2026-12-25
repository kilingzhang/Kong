//go:build !ios && !android

package codex

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

const pictureInstructions = "You draw pictures. Make exactly one picture of what the message describes with your image generation tool, and go by the pictures that come with it. Then answer with the word done. Use no other tool, and never answer with words in place of the picture."

// CanMakePictures reports whether Codex is signed in to an account whose
// models draw.
func (d *Driver) CanMakePictures(ctx context.Context) bool {
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil || proc == nil || proc.Client == nil {
		return false
	}
	can, err := proc.Client.ModelProvider.CapabilitiesRead(ctx, protocol.ModelProviderCapabilitiesReadParams{})
	if err != nil || !can.ImageGeneration {
		return false
	}
	account, err := proc.Client.Account.Get(ctx, protocol.GetAccountParams{})
	return err == nil && account.Account != nil
}

// MakePicture draws one picture in a throwaway thread.
func (d *Driver) MakePicture(ctx context.Context, prompt string, like []string) ([]byte, error) {
	res, err := d.runBare(ctx, appserver.RunOptions{Prompt: prompt, Images: like, BaseInstructions: protocol.Ptr(pictureInstructions)}, func(cfg map[string]any) {
		if on, ok := cfg["features"].(map[string]bool); ok {
			on["image_generation"] = true
		}
	})
	if err != nil {
		return nil, err
	}
	for _, it := range res.Items {
		made, ok := it.Value.(*protocol.ImageGenerationThreadItem)
		if !ok {
			continue
		}
		if made.Failure != nil {
			return nil, errors.New("the picture limit of the account is reached")
		}
		saved := strings.TrimSpace(derefStr(made.SavedPath))
		if saved != "" {
			defer os.Remove(saved) // the bot keeps its own copy
		}
		if data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(derefStr(made.Result))); err == nil && len(data) > 0 {
			return data, nil
		}
		if saved != "" {
			return os.ReadFile(saved)
		}
	}
	return nil, errors.New("codex drew no picture")
}

var _ agentsvc.PictureMaker = (*Driver)(nil)
