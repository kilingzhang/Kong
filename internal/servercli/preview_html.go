package servercli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"kong/internal/genui"
)

func runPreviewHTMLCommand(args []string) int {
	if len(args) > 0 {
		fmt.Fprintln(os.Stderr, "Usage: Kong __internal preview-html < request.json")
		return 2
	}
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, genui.MaxFragmentBytes+64*1024))
	if err != nil {
		fmt.Fprintf(os.Stderr, "preview-html: read stdin: %v\n", err)
		return 1
	}
	var req genui.PreviewRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		fmt.Fprintf(os.Stderr, "preview-html: invalid request: %v\n", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	res, err := genui.PreviewHTML(ctx, req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "preview-html: %v\n", err)
		return 1
	}
	if err := json.NewEncoder(os.Stdout).Encode(res); err != nil {
		fmt.Fprintf(os.Stderr, "preview-html: encode response: %v\n", err)
		return 1
	}
	return 0
}
