package feishu

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Bounded Range reads avoid the SDK's large-resource streaming limitation.
// Never drain an oversized/failed response: cancellation and the total byte
// budget apply to the network transfer as well as the stored file.
func (p *Platform) assistantResource(ctx context.Context, r assistantResource, budget int64) ([]byte, error) {
	if budget <= 0 || budget > 8<<20 {
		return nil, fmt.Errorf("attachment limit exceeded")
	}
	token, err := p.fetchResourceTokenOrDefault(ctx)
	if err != nil {
		return nil, fmt.Errorf("attachment authentication failed")
	}
	kind := r.kind
	if kind == "audio" {
		kind = "file"
	}
	endpoint := strings.TrimRight(p.domain, "/") + "/open-apis/im/v1/messages/" + url.PathEscape(r.messageID) + "/resources/" + url.PathEscape(r.key) + "?type=" + kind
	var data []byte
	total := int64(-1)
	for int64(len(data)) < budget {
		offset := int64(len(data))
		end := min(offset+(1<<20)-1, budget-1)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, end))
		resp, err := p.resourceDownloadHTTP.Do(req)
		if err != nil {
			return nil, fmt.Errorf("attachment transfer failed")
		}
		if resp.StatusCode == http.StatusOK && offset == 0 {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, budget+1))
			resp.Body.Close()
			if readErr != nil || int64(len(body)) > budget || resp.ContentLength >= 0 && int64(len(body)) != resp.ContentLength {
				return nil, fmt.Errorf("attachment incomplete or too large")
			}
			return body, nil
		}
		var start, finish, size int64
		n, parseErr := fmt.Sscanf(resp.Header.Get("Content-Range"), "bytes %d-%d/%d", &start, &finish, &size)
		if resp.StatusCode != http.StatusPartialContent || parseErr != nil || n != 3 || start != offset || finish < start || finish != min(end, size-1) || size <= finish || size > budget || total != -1 && size != total {
			resp.Body.Close()
			return nil, fmt.Errorf("invalid attachment range or size")
		}
		total = size
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, finish-start+2))
		resp.Body.Close()
		if readErr != nil || int64(len(body)) != finish-start+1 {
			return nil, fmt.Errorf("incomplete attachment range")
		}
		data = append(data, body...)
		if int64(len(data)) == total {
			return data, nil
		}
	}
	return nil, fmt.Errorf("attachment limit exceeded")
}
