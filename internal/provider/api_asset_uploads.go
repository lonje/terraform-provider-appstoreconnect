package provider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

type httpHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// uploadOperation is the specification's UploadOperation: one part of a file
// to send to the URL it names.
type uploadOperation struct {
	Method         string       `json:"method"`
	URL            string       `json:"url"`
	Length         int64        `json:"length"`
	Offset         int64        `json:"offset"`
	RequestHeaders []httpHeader `json:"requestHeaders,omitempty"`
}

// maxAssetErrorBytes caps how much of a failed upload's answer goes into the
// error.
const maxAssetErrorBytes = 512

// uploadAsset carries out the upload operations App Store Connect gave for an
// asset, each sending its part of data to the URL it names. The requests go to
// Apple's asset storage, not to the API, so they carry only the operation's
// own headers and never the API's bearer token.
func uploadAsset(ctx context.Context, client *http.Client, operations []uploadOperation, data []byte) error {
	if len(operations) == 0 {
		return errors.New("the asset came without upload operations")
	}
	for i, op := range operations {
		if op.Offset < 0 || op.Length < 0 || op.Offset+op.Length > int64(len(data)) {
			return fmt.Errorf("upload operation %d asks for bytes %d to %d of a %d-byte file", i+1, op.Offset, op.Offset+op.Length, len(data))
		}
		target, err := url.Parse(op.URL)
		if err != nil || (target.Scheme != "https" && target.Scheme != "http") || target.Host == "" {
			return fmt.Errorf("upload operation %d has an invalid URL", i+1)
		}
		method := op.Method
		if method == "" {
			method = http.MethodPut
		}
		part := data[op.Offset : op.Offset+op.Length]
		req, err := http.NewRequestWithContext(ctx, method, op.URL, bytes.NewReader(part))
		if err != nil {
			return fmt.Errorf("upload operation %d: %w", i+1, err)
		}
		req.ContentLength = int64(len(part))
		for _, header := range op.RequestHeaders {
			req.Header.Set(header.Name, header.Value)
		}
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("upload operation %d of %d failed: %w", i+1, len(operations), err)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxAssetErrorBytes))
		_ = resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			return fmt.Errorf("upload operation %d of %d failed with HTTP %d: %s", i+1, len(operations), resp.StatusCode, strings.TrimSpace(string(body)))
		}
	}
	return nil
}
