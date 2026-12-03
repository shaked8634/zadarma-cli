package client

import (
	"fmt"
	"net/url"
)

// GetSIPRedirections retrieves call forwarding settings for one SIP login or all logins.
func (c *Client) GetSIPRedirections(id string) ([]map[string]interface{}, error) {
	params := url.Values{}
	if id != "" {
		if err := ValidateResourceID(id); err != nil {
			return nil, err
		}
		params.Set("id", id)
	}
	var raw struct {
		Status string                   `json:"status"`
		Info   []map[string]interface{} `json:"info"`
	}
	if err := c.Get("/sip/redirection/", params, &raw); err != nil {
		return nil, err
	}
	if raw.Status != "success" {
		return nil, ProviderErrorf("API error: %s", raw.Status)
	}
	return raw.Info, nil
}

// SetSIPForwardingStatus toggles forwarding for a SIP login without changing its destination.
func (c *Client) SetSIPForwardingStatus(id, status string) (map[string]interface{}, error) {
	if err := ValidateResourceID(id); err != nil {
		return nil, err
	}
	if status != "on" && status != "off" {
		return nil, fmt.Errorf("status must be on or off")
	}
	return sipRedirectionPut(c, url.Values{"id": {id}, "status": {status}})
}

// SetSIPForwardingDestination changes the phone destination and condition, without toggling status.
func (c *Client) SetSIPForwardingDestination(id, number, condition string) (map[string]interface{}, error) {
	if err := ValidateResourceID(id); err != nil {
		return nil, err
	}
	if err := ValidatePhoneNumber(number); err != nil {
		return nil, err
	}
	if condition != "" && condition != "always" && condition != "unavailable" {
		return nil, fmt.Errorf("condition must be always or unavailable")
	}
	params := url.Values{"id": {id}, "type": {"phone"}, "number": {number}}
	if condition != "" {
		params.Set("condition", condition)
	}
	return sipRedirectionPut(c, params)
}

func sipRedirectionPut(c *Client, params url.Values) (map[string]interface{}, error) {
	var raw map[string]interface{}
	if err := c.Put("/sip/redirection/", params, nil, &raw); err != nil {
		return nil, err
	}
	if raw["status"] != "success" {
		return nil, ProviderErrorf("API error: %v", raw["message"])
	}
	return raw, nil
}

// GetSIPs fetches all SIP accounts.
func (c *Client) GetSIPs() ([]map[string]interface{}, error) {
	method := "/sip/"
	params := url.Values{}

	var resp struct {
		Status string                   `json:"status"`
		SIPs   []map[string]interface{} `json:"sips"`
	}

	if err := c.Get(method, params, &resp); err != nil {
		return nil, err
	}

	if resp.Status != "success" {
		return nil, ProviderErrorf("API error: %s", resp.Status)
	}

	return resp.SIPs, nil
}

// GetSIPStatus fetches the status of a specific SIP account.
func (c *Client) GetSIPStatus(id string) (isOnline bool, err error) {
	if err := ValidateResourceID(id); err != nil {
		return false, err
	}
	method := "/sip/" + id + "/status/"
	params := url.Values{}

	var resp struct {
		Status   string `json:"status"`
		SIP      string `json:"sip"`
		IsOnline string `json:"is_online"`
	}

	if err := c.Get(method, params, &resp); err != nil {
		return false, err
	}

	if resp.Status != "success" {
		return false, ProviderErrorf("API error: %s", resp.Status)
	}

	return resp.IsOnline == "true", nil
}

// SetSipCallerID sets the caller ID for a specific SIP account.
func (c *Client) SetSipCallerID(id, number string) (map[string]interface{}, error) {
	method := "/sip/callerid/"
	params := url.Values{}
	params.Set("id", id)
	params.Set("number", number)

	var raw map[string]interface{}
	if err := c.Put(method, params, nil, &raw); err != nil {
		return nil, err
	}

	if st, _ := raw["status"].(string); st != "success" {
		msg := st
		if m, _ := raw["message"].(string); m != "" {
			msg = m
		}
		if msg == "" {
			return nil, ProviderErrorf("API error: unknown status")
		}
		return nil, ProviderErrorf("API error: %s", msg)
	}

	// Return everything except status
	out := map[string]interface{}{}
	for k, v := range raw {
		if k == "status" || k == "message" {
			continue
		}
		out[k] = v
	}

	return out, nil
}
