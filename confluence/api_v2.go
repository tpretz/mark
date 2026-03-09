package confluence

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/reconquest/karma-go"
)

// V2 response types for the Confluence REST API v2.
// These are internal types used for JSON unmarshaling; they are converted to
// the shared PageInfo / AttachmentInfo / LabelInfo types before being returned.

type v2Space struct {
	ID         string `json:"id"`
	Key        string `json:"key"`
	Name       string `json:"name"`
	HomepageID string `json:"homepageId"`
}

type v2Page struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Title    string `json:"title"`
	SpaceID  string `json:"spaceId"`
	ParentID string `json:"parentId"`
	Version  struct {
		Number    int64  `json:"number"`
		Message   string `json:"message"`
		MinorEdit bool   `json:"minorEdit"`
	} `json:"version"`
	Links struct {
		Webui string `json:"webui"`
	} `json:"_links"`
}

type v2Attachment struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Title   string `json:"title"`
	Comment string `json:"comment"`
	Links   struct {
		Download string `json:"download"`
	} `json:"_links"`
}

// toPageInfo converts a v2Page to the shared PageInfo type.
func (p *v2Page) toPageInfo(baseURL string) *PageInfo {
	info := &PageInfo{
		ID:    p.ID,
		Title: p.Title,
		Type:  "page",
	}
	info.Version.Number = p.Version.Number
	info.Version.Message = p.Version.Message
	info.Links.Full = p.Links.Webui
	info.Links.Base = baseURL

	if p.ParentID != "" {
		info.Ancestors = []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		}{
			{ID: p.ParentID},
		}
	}

	return info
}

// getSpaceIDV2 resolves a space key to its numeric V2 ID, caching the result.
func (api *API) getSpaceIDV2(spaceKey string) (string, error) {
	if id, ok := api.spaceKeyToID[spaceKey]; ok {
		return id, nil
	}

	result := struct {
		Results []v2Space `json:"results"`
	}{}

	request, err := api.restV2.Res("spaces", &result).Get(map[string]string{
		"keys": spaceKey,
	})
	if err != nil {
		return "", err
	}

	if request.Raw.StatusCode != http.StatusOK {
		return "", newErrorStatusNotOK(request)
	}

	if len(result.Results) == 0 {
		return "", fmt.Errorf("space %q not found via V2 API", spaceKey)
	}

	api.spaceKeyToID[spaceKey] = result.Results[0].ID
	return result.Results[0].ID, nil
}

// findRootPageV2 returns the space's homepage as the root page.
func (api *API) findRootPageV2(space string) (*PageInfo, error) {
	homepage, err := api.findHomePageV2(space)
	if err != nil {
		return nil, karma.Format(err, "can't obtain root page from space %q via V2 API", space)
	}
	return homepage, nil
}

// findHomePageV2 looks up the space by key and returns its homepage.
func (api *API) findHomePageV2(space string) (*PageInfo, error) {
	result := struct {
		Results []v2Space `json:"results"`
	}{}

	request, err := api.restV2.Res("spaces", &result).Get(map[string]string{
		"keys": space,
	})
	if err != nil {
		return nil, err
	}

	if request.Raw.StatusCode != http.StatusOK || len(result.Results) == 0 {
		if request.Raw.StatusCode != http.StatusOK {
			return nil, newErrorStatusNotOK(request)
		}
		return nil, fmt.Errorf("space %q not found via V2 API", space)
	}

	spaceInfo := result.Results[0]
	api.spaceKeyToID[space] = spaceInfo.ID

	if spaceInfo.HomepageID == "" {
		return nil, fmt.Errorf("space %q has no homepage", space)
	}

	return api.getPageByIDV2(spaceInfo.HomepageID)
}

// findPageV2 searches for a page by space key, title, and type using the V2 API.
func (api *API) findPageV2(space string, title string, pageType string) (*PageInfo, error) {
	spaceID, err := api.getSpaceIDV2(space)
	if err != nil {
		return nil, karma.Format(err, "unable to resolve space ID for %q", space)
	}

	endpoint := "pages"
	if pageType == "blogpost" {
		endpoint = "blogposts"
	}

	payload := map[string]string{
		"space-id": spaceID,
		"status":   "current",
	}
	if title != "" {
		payload["title"] = title
	}

	result := struct {
		Results []v2Page `json:"results"`
		Links   struct {
			Base string `json:"base"`
		} `json:"_links"`
	}{}

	request, err := api.restV2.Res(endpoint, &result).Get(payload)
	if err != nil {
		return nil, err
	}

	if request.Raw.StatusCode != http.StatusNotFound && request.Raw.StatusCode != http.StatusOK {
		return nil, newErrorStatusNotOK(request)
	}

	if len(result.Results) == 0 {
		return nil, nil
	}

	page := result.Results[0].toPageInfo(result.Links.Base)
	if pageType == "blogpost" {
		page.Type = "blogpost"
	}

	return page, nil
}

// getPageByIDV2 retrieves a page by ID using the V2 API.
// It tries the pages endpoint first, then falls back to blogposts.
func (api *API) getPageByIDV2(pageID string) (*PageInfo, error) {
	var page v2Page

	request, err := api.restV2.Res(
		"pages/"+pageID, &page,
	).Get(map[string]string{"body-format": "storage"})
	if err != nil {
		return nil, err
	}

	if request.Raw.StatusCode == http.StatusNotFound {
		// Try blogposts endpoint
		var blogpost v2Page
		request, err = api.restV2.Res(
			"blogposts/"+pageID, &blogpost,
		).Get(map[string]string{"body-format": "storage"})
		if err != nil {
			return nil, err
		}

		if request.Raw.StatusCode != http.StatusOK {
			return nil, newErrorStatusNotOK(request)
		}

		info := blogpost.toPageInfo("")
		info.Type = "blogpost"
		return info, nil
	}

	if request.Raw.StatusCode != http.StatusOK {
		return nil, newErrorStatusNotOK(request)
	}

	return page.toPageInfo(""), nil
}

// createPageV2 creates a new page using the V2 API.
func (api *API) createPageV2(space string, pageType string, parent *PageInfo, title string, body string) (*PageInfo, error) {
	spaceID, err := api.getSpaceIDV2(space)
	if err != nil {
		return nil, karma.Format(err, "unable to resolve space ID for %q", space)
	}

	endpoint := "pages"
	if pageType == "blogpost" {
		endpoint = "blogposts"
	}

	payload := map[string]interface{}{
		"spaceId": spaceID,
		"status":  "current",
		"title":   title,
		"body": map[string]interface{}{
			"representation": "storage",
			"value":          body,
		},
	}

	if parent != nil && pageType != "blogpost" {
		payload["parentId"] = parent.ID
	}

	var result v2Page
	request, err := api.restV2.Res(endpoint, &result).Post(payload)
	if err != nil {
		return nil, err
	}

	if request.Raw.StatusCode != http.StatusOK && request.Raw.StatusCode != http.StatusCreated {
		return nil, newErrorStatusNotOK(request)
	}

	info := result.toPageInfo("")
	if pageType == "blogpost" {
		info.Type = "blogpost"
	}

	return info, nil
}

// updatePageV2 updates an existing page using the V2 API.
func (api *API) updatePageV2(page *PageInfo, newContent string, minorEdit bool, versionMessage string) error {
	nextPageVersion := page.Version.Number + 1

	endpoint := "pages"
	if page.Type == "blogpost" {
		endpoint = "blogposts"
	}

	payload := map[string]interface{}{
		"id":     page.ID,
		"status": "current",
		"title":  page.Title,
		"version": map[string]interface{}{
			"number":    nextPageVersion,
			"message":   versionMessage,
			"minorEdit": minorEdit,
		},
		"body": map[string]interface{}{
			"representation": "storage",
			"value":          newContent,
		},
	}

	request, err := api.restV2.Res(
		endpoint+"/"+page.ID, &map[string]interface{}{},
	).Put(payload)
	if err != nil {
		return err
	}

	if request.Raw.StatusCode != http.StatusOK {
		return newErrorStatusNotOK(request)
	}

	return nil
}

// getAttachmentsV2 lists attachments for a page using the V2 API.
func (api *API) getAttachmentsV2(pageID string) ([]AttachmentInfo, error) {
	result := struct {
		Results []v2Attachment `json:"results"`
	}{}

	request, err := api.restV2.Res(
		"pages/"+pageID+"/attachments", &result,
	).Get(map[string]string{})
	if err != nil {
		return nil, err
	}

	if request.Raw.StatusCode != http.StatusOK {
		return nil, newErrorStatusNotOK(request)
	}

	attachments := make([]AttachmentInfo, len(result.Results))
	for i, a := range result.Results {
		attachments[i] = AttachmentInfo{
			Filename: a.Title,
			ID:       a.ID,
		}
		attachments[i].Metadata.Comment = a.Comment
		attachments[i].Links.Download = a.Links.Download
	}

	return attachments, nil
}

// getPageLabelsV2 retrieves labels for a page using the V2 API.
func (api *API) getPageLabelsV2(page *PageInfo, prefix string) (*LabelInfo, error) {
	result := struct {
		Results []Label `json:"results"`
	}{}

	endpoint := "pages"
	if page.Type == "blogpost" {
		endpoint = "blogposts"
	}

	payload := map[string]string{}
	if prefix != "" {
		payload["prefix"] = prefix
	}

	request, err := api.restV2.Res(
		endpoint+"/"+page.ID+"/labels", &result,
	).Get(payload)
	if err != nil {
		return nil, err
	}

	if request.Raw.StatusCode != http.StatusOK {
		return nil, newErrorStatusNotOK(request)
	}

	return &LabelInfo{
		Labels: result.Results,
		Size:   len(result.Results),
	}, nil
}

// addPageLabelsV2 adds labels to a page using the V2 API.
func (api *API) addPageLabelsV2(page *PageInfo, newLabels []string) (*LabelInfo, error) {
	labels := []map[string]interface{}{}
	for _, label := range newLabels {
		if label != "" {
			labels = append(labels, map[string]interface{}{
				"prefix": "global",
				"name":   label,
			})
		}
	}

	endpoint := "pages"
	if page.Type == "blogpost" {
		endpoint = "blogposts"
	}

	request, err := api.restV2.Res(
		endpoint+"/"+page.ID+"/labels", &LabelInfo{},
	).Post(labels)
	if err != nil {
		return nil, err
	}

	if request.Raw.StatusCode != http.StatusOK && request.Raw.StatusCode != http.StatusCreated {
		return nil, newErrorStatusNotOK(request)
	}

	return request.Response.(*LabelInfo), nil
}

// deletePageLabelV2 deletes a label from a page using the V2 API.
// V2 requires the label ID for deletion, so we look it up by name first.
func (api *API) deletePageLabelV2(page *PageInfo, labelName string) (*LabelInfo, error) {
	labels, err := api.getPageLabelsV2(page, "")
	if err != nil {
		return nil, karma.Format(err, "unable to get page labels for deletion")
	}

	var labelID string
	for _, label := range labels.Labels {
		if strings.EqualFold(label.Name, labelName) {
			labelID = label.ID
			break
		}
	}

	if labelID == "" {
		return labels, nil
	}

	request, err := api.restV2.Res(
		"labels/"+labelID, &map[string]interface{}{},
	).Delete()
	if err != nil {
		return nil, err
	}

	if request.Raw.StatusCode != http.StatusOK && request.Raw.StatusCode != http.StatusNoContent {
		return nil, newErrorStatusNotOK(request)
	}

	return labels, nil
}
