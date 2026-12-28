package licence

import (
	"encoding/json"
	"testing"
)

// fuzzRecord checks that open never panics on raw, that what verifies
// passes its rules, and that a record Parse reads reads the same again.
func fuzzRecord(t *testing.T, raw []byte, verify func([]byte) error) {
	if r, err := Parse(raw); err == nil {
		again, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		r2, err := Parse(again)
		if err != nil || r2.Body != r.Body || r2.Sig != r.Sig || r2.Cert.Body != r.Cert.Body {
			t.Fatalf("a parsed record does not parse the same again: %v", err)
		}
	}
	_ = verify(raw)
}

func FuzzParseLicence(f *testing.F) {
	s, v := testSigner(f)
	f.Add(mustSign(f, s, FormatLicence, testLicence()))
	sub := testLicence()
	sub.Kind, sub.Product, sub.Expires = KindSubscription, "pro", sub.Issued+86400
	f.Add(mustSign(f, s, FormatLicence, sub))
	f.Add([]byte(`{"format":"kario-licence/1","body":"{}","key":"0123456789abcdef","sig":"","cert":{}}`))
	f.Add([]byte(`null`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		fuzzRecord(t, raw, func(raw []byte) error {
			l, err := v.Licence(raw)
			if err == nil && l.check() != nil {
				t.Fatalf("verified a licence its rules refuse: %+v", l)
			}
			return err
		})
	})
}

func FuzzParseReceipt(f *testing.F) {
	s, v := testSigner(f)
	f.Add(mustSign(f, s, FormatReceipt, testReceipt()))
	f.Add(mustSign(f, s, FormatLicence, testLicence()))
	f.Add([]byte(`{"format":"kario-receipt/1","body":"{\"quantity\":1e999}","key":"0123456789abcdef","sig":"AAAA"}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		fuzzRecord(t, raw, func(raw []byte) error {
			rc, err := v.Receipt(raw)
			if err == nil && rc.check() != nil {
				t.Fatalf("verified a receipt its rules refuse: %+v", rc)
			}
			return err
		})
	})
}

func FuzzParseAssertion(f *testing.F) {
	s, v := testIssuer(f)
	f.Add(mustSign(f, s, FormatAssertion, testAssertion()))
	long := testAssertion()
	long.Audience = overAudience
	f.Add(mustSign(f, s, FormatAssertion, long))
	ls, _ := testSigner(f)
	f.Add(mustSign(f, ls, FormatLicence, testLicence()))
	f.Add([]byte(`{"format":"kario-account-assert/1","body":"{\"audience\":\"http://[::1\"}","key":"0123456789abcdef","sig":"AAAA"}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		fuzzRecord(t, raw, func(raw []byte) error {
			a, err := v.Assertion(raw)
			if err == nil && a.check() != nil {
				t.Fatalf("verified an assertion its rules refuse: %+v", a)
			}
			return err
		})
	})
}

func FuzzParseStatement(f *testing.F) {
	f.Add(Statement{Account: "a@b", App: "com.example.paid", Quantity: 1, Price: 600, Nonce: "n", Time: 1}.Payload())
	f.Add(StatementPrefix + `{"account":"a"}`)
	f.Fuzz(func(t *testing.T, payload string) {
		st, err := ParseStatement(payload)
		if err != nil {
			return
		}
		if again, err := ParseStatement(st.Payload()); err != nil || *again != *st {
			t.Fatalf("a statement does not parse the same again: %+v, %v", again, err)
		}
	})
}
