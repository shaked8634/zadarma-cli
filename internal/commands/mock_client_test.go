package commands

// MockClient is a mock client for testing command handlers.
type MockClient struct {
	balance  interface{}
	currency string
	err      error
	webhooks map[string]interface{}
}

func (m *MockClient) GetBalance() (interface{}, string, error) {
	return m.balance, m.currency, m.err
}

func (m *MockClient) GetSIPs() ([]map[string]interface{}, error) {
	if m.err != nil {
		return nil, m.err
	}
	return []map[string]interface{}{
		{"sip_user": "user1", "status": "active"},
	}, nil
}

func (m *MockClient) SendSMS(phoneNumber, message, sender string) (map[string]interface{}, error) {
	if m.err != nil {
		return nil, m.err
	}
	return map[string]interface{}{"status": "success", "messages": 1}, nil
}

func (m *MockClient) SendSMSWithLanguage(phoneNumber, message, sender, language string) (map[string]interface{}, error) {
	return m.SendSMS(phoneNumber, message, sender)
}
func (m *MockClient) GetSMSTemplates(language string, skip, limit int) (map[string]interface{}, error) {
	if m.err != nil {
		return nil, m.err
	}
	return map[string]interface{}{"list": []interface{}{}}, nil
}

func (m *MockClient) GetSMSSenders(phones string) ([]map[string]interface{}, error) {
	if m.err != nil {
		return nil, m.err
	}
	return []map[string]interface{}{
		{"sender_id": "Zadarma", "type": "alpha"},
	}, nil
}

func (m *MockClient) GetDirectNumbers(numbers ...string) ([]map[string]interface{}, error) {
	if m.err != nil {
		return nil, m.err
	}
	return []map[string]interface{}{
		{"number": "123456789012", "country": "Israel", "status": "on"},
	}, nil
}

func (m *MockClient) GetDirectCountries() ([]map[string]interface{}, error) {
	if m.err != nil {
		return nil, m.err
	}
	return []map[string]interface{}{
		{"id": "US", "name": "United States"},
	}, nil
}

func (m *MockClient) GetDirectCountry(country string) ([]map[string]interface{}, error) {
	if m.err != nil {
		return nil, m.err
	}
	return []map[string]interface{}{
		{"id": "212", "name": "New York"},
	}, nil
}

func (m *MockClient) GetDirectNumber(number string) (map[string]interface{}, error) {
	if m.err != nil {
		return nil, m.err
	}
	return map[string]interface{}{"number": number, "status": "available"}, nil
}

func (m *MockClient) GetPBXInfo(pbxID, numbers string) (map[string]interface{}, error) {
	if m.err != nil {
		return nil, m.err
	}
	return map[string]interface{}{"name": "My PBX", "status": "active"}, nil
}

func (m *MockClient) SetWebhook(urlStr string) (map[string]interface{}, error) {
	if m.err != nil {
		return nil, m.err
	}
	if m.webhooks == nil {
		m.webhooks = map[string]interface{}{"hooks": map[string]interface{}{"sms": true}}
	}
	m.webhooks["url"] = urlStr
	return map[string]interface{}{"url": urlStr, "status": "set"}, nil
}

func (m *MockClient) GetWebhooks() (map[string]interface{}, error) {
	if m.err != nil {
		return nil, m.err
	}
	if m.webhooks != nil {
		return m.webhooks, nil
	}
	return map[string]interface{}{"url": "https://example.com/webhook", "hooks": map[string]string{"sms": "true"}}, nil
}

func (m *MockClient) SetWebhookHooks(enableSMS bool) (map[string]interface{}, error) {
	return m.SetWebhookHook("sms", enableSMS)
}

func (m *MockClient) SetWebhookHook(name string, enabled bool) (map[string]interface{}, error) {
	if m.err != nil {
		return nil, m.err
	}
	if m.webhooks == nil {
		m.webhooks = map[string]interface{}{"url": "https://example.com/webhook", "hooks": map[string]interface{}{}}
	}
	hooks, _ := m.webhooks["hooks"].(map[string]interface{})
	if hooks == nil {
		hooks = map[string]interface{}{}
		m.webhooks["hooks"] = hooks
	}
	hooks[name] = enabled
	return map[string]interface{}{"hooks": hooks}, nil
}

func (m *MockClient) DeleteWebhook() (map[string]interface{}, error) {
	if m.err != nil {
		return nil, m.err
	}
	if m.webhooks == nil {
		m.webhooks = map[string]interface{}{"url": "", "hooks": map[string]interface{}{"sms": true}}
	} else {
		m.webhooks["url"] = ""
	}
	return map[string]interface{}{"url": ""}, nil
}

func (m *MockClient) GetPBXInternalStatus(pbxID string) (map[string]interface{}, error) {
	if m.err != nil {
		return nil, m.err
	}
	return map[string]interface{}{"pbx_id": pbxID, "is_online": "true"}, nil
}

func (m *MockClient) GetPBXInternalInfo(pbxID string) (map[string]interface{}, error) {
	if m.err != nil {
		return nil, m.err
	}
	return map[string]interface{}{"pbx_id": pbxID, "title": "Main Office"}, nil
}

func (m *MockClient) GetStatistics(startTime, endTime, sip string, costOnly bool) (map[string]interface{}, error) {
	if m.err != nil {
		return nil, m.err
	}
	return map[string]interface{}{"total_cost": "10.50", "calls": 100}, nil
}
