package sms

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoginResponse_ErrCodeAcceptsStringOrNumber(t *testing.T) {
	cases := map[string]struct {
		body string
		want FlexString
	}{
		"numeric errCode (failed login)": {`{"status":"failed","comment":"x","errCode":104}`, "104"},
		"string errCode":                 {`{"status":"failed","comment":"x","errCode":"104"}`, "104"},
		"empty string errCode":           {`{"status":"success","token":"t","errCode":""}`, ""},
		"null errCode":                   {`{"status":"success","token":"t","errCode":null}`, ""},
		"missing errCode":                {`{"status":"success","token":"t"}`, ""},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var resp LoginResponse
			require.NoError(t, json.Unmarshal([]byte(tc.body), &resp))
			assert.Equal(t, tc.want, resp.ErrCode)
		})
	}
}

func TestSendSMSResponse_ErrCodeAcceptsNumber(t *testing.T) {
	var resp SendSMSResponse
	require.NoError(t, json.Unmarshal([]byte(`{"status":"failed","comment":"x","errCode":2001}`), &resp))
	assert.Equal(t, FlexString("2001"), resp.ErrCode)
}
