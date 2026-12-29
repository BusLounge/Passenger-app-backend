package sms

import "net/http"

// Test hooks: the tests live in test/, outside this package, so the few private
// pieces they check are exposed here. Do not use these outside tests.

func (d *DialogGateway) APIURLForTest() string       { return d.apiURL }
func (d *DialogGateway) UsernameForTest() string     { return d.username }
func (d *DialogGateway) PasswordForTest() string     { return d.password }
func (d *DialogGateway) MaskForTest() string         { return d.mask }
func (d *DialogGateway) ClientForTest() *http.Client { return d.client }
func (d *DialogGateway) TokenForTest() string        { return d.token }
func (d *DialogGateway) IsTokenValidForTest() bool   { return d.isTokenValid() }
