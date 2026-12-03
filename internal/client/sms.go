package client

import (
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"strings"
	"unicode/utf8"
)

// SendSMS sends an SMS message.
func (c *Client) SendSMS(phoneNumber, message, sender string) (map[string]interface{}, error) {
	return c.SendSMSWithLanguage(phoneNumber, message, sender, "")
}

// SendSMSWithLanguage sends an SMS, optionally selecting a template language.
func (c *Client) SendSMSWithLanguage(phoneNumber, message, sender, language string) (map[string]interface{}, error) {
	method := "/sms/send/"
	params := url.Values{}
	params.Set("number", phoneNumber)
	params.Set("message", message)
	if sender != "" {
		params.Set("sender", sender)
	}
	if language != "" {
		params.Set("language", language)
	}

	// Use a generic map to get the full API response
	var raw map[string]interface{}
	if err := c.Post(method, params, nil, &raw); err != nil {
		if source, ok := err.(*SourceError); ok && source.Kind == ErrorRuntime {
			return nil, WrapError(ErrorRuntime, fmt.Errorf("SMS send outcome uncertain; provider may have accepted the request: %w", err))
		}
		return nil, err
	}

	status, _ := raw["status"].(string)
	if status != "success" {
		if status == "" {
			status = "unknown"
		}
		reason := boundedReason(fmt.Sprint(raw["message"]))
		if reason == "" || reason == "<nil>" {
			return nil, ProviderErrorf("API error: %s", status)
		}
		return nil, ProviderErrorf("API error: %s: %s", status, reason)
	}
	annotateSMSResult(raw)

	// Return the full response for complete output
	return raw, nil
}

// GetSMSTemplates returns the provider's unwrapped template-list response.
// skip is a 0-based offset and limit must be from 1 to 1000.
func (c *Client) GetSMSTemplates(language string, skip, limit int) (map[string]interface{}, error) {
	if skip < 0 {
		return nil, fmt.Errorf("skip must be 0 or greater")
	}
	if limit < 1 || limit > 1000 {
		return nil, fmt.Errorf("limit must be from 1 to 1000")
	}
	params := url.Values{}
	params.Set("skip", fmt.Sprint(skip))
	params.Set("limit", fmt.Sprint(limit))
	if language != "" {
		params.Set("language", language)
	}
	var raw map[string]interface{}
	if err := c.Get("/sms/templates/", params, &raw); err != nil {
		return nil, err
	}
	if status, ok := raw["status"].(string); ok && status != "success" {
		return nil, ProviderErrorf("API error: %s", status)
	}
	if _, ok := raw["list"]; !ok {
		return nil, ProviderErrorf("unexpected SMS templates response: missing list")
	}
	return raw, nil
}

func annotateSMSResult(raw map[string]interface{}) {
	accepted := 0
	if details, ok := raw["sms_detalization"].([]interface{}); ok {
		accepted = len(details)
	}
	denied, _ := raw["denied_numbers"].([]interface{})
	state := "success"
	if len(denied) > 0 {
		if accepted > 0 {
			state = "partial"
		} else {
			state = "denied"
		}
	}
	raw["outcome"] = state
	raw["accepted_recipients"] = accepted
	raw["denied_recipients"] = len(denied)
	for _, item := range denied {
		if row, ok := item.(map[string]interface{}); ok {
			if reason, ok := row["message"].(string); ok {
				row["message"] = boundedReason(reason)
			}
		}
	}
}

func boundedReason(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > 240 {
		s = string([]rune(s)[:240])
	}
	return html.EscapeString(s)
}

// GetSMSSenders returns the list of valid SMS senders to a given number.
func (c *Client) GetSMSSenders(phones string) ([]map[string]interface{}, error) {
	method := "/sms/senderid/"
	params := url.Values{}
	params.Set("phones", phones)

	// Use a raw response container because API may return different shapes
	var raw map[string]json.RawMessage
	if err := c.Get(method, params, &raw); err != nil {
		return nil, err
	}

	// Check status field first if present
	if stRaw, ok := raw["status"]; ok {
		var st string
		_ = json.Unmarshal(stRaw, &st)
		if st != "success" {
			if st == "" {
				return nil, ProviderErrorf("API error: unknown status")
			}
			return nil, ProviderErrorf("API error: %s", st)
		}
	}

	// Normalize two possible shapes:
	// 1) {"data":[{"sender_id":"...","type":"..."}]}
	// 2) {"senders":["Teamsale", ...]}

	var result []map[string]interface{}

	if dataRaw, ok := raw["data"]; ok {
		// Try to unmarshal as []map[string]interface{}
		var arr []map[string]interface{}
		if err := json.Unmarshal(dataRaw, &arr); err == nil {
			result = arr
		}
	}

	if len(result) == 0 {
		if sendersRaw, ok := raw["senders"]; ok {
			var arr []string
			if err := json.Unmarshal(sendersRaw, &arr); err == nil {
				for _, s := range arr {
					result = append(result, map[string]interface{}{"sender_id": s, "type": ""})
				}
			}
		}
	}

	// If still empty, return error
	if len(result) == 0 {
		return nil, ProviderErrorf("no senders found or unexpected response shape")
	}

	return result, nil
}
