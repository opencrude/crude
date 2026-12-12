package kernelruntime

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

func TestSignMatchesJupyterHMAC(t *testing.T) {
	got := string(sign([]byte("key"), []byte("ab"), []byte("cd")))
	if len(got) != 64 {
		t.Fatalf("signature length %d", len(got))
	}
	if !verify([]byte("key"), []byte(got), []byte("abcd")) {
		t.Fatal("verify rejected its own signature over the same bytes")
	}
	upper := bytes.ToUpper([]byte(got))
	if !verify([]byte("key"), upper, []byte("abcd")) {
		t.Fatal("verify must accept upper-case hex")
	}
	if verify([]byte("other"), []byte(got), []byte("abcd")) {
		t.Fatal("verify accepted a signature made with another key")
	}
	if verify([]byte("key"), []byte("zz"), []byte("abcd")) {
		t.Fatal("verify accepted malformed hex")
	}
}

func TestSignKnownVector(t *testing.T) {
	// RFC 4231 test case 2: key "Jefe", data "what do ya want for nothing?".
	got := string(sign([]byte("Jefe"), []byte("what do ya want "), []byte("for nothing?")))
	const want = "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843"
	if got != want {
		t.Fatalf("sign = %s, want %s", got, want)
	}
}

func TestWireRoundTrip(t *testing.T) {
	key := []byte("secret")
	in := message{
		Identities: [][]byte{[]byte("id-1"), []byte("id-2")},
		Header:     newHeader("session", "", "execute_request"),
		RawParent:  json.RawMessage(`{"msg_id":"parent","session":"s","username":"u","date":"d","msg_type":"input_request","version":"5.3","subshell_id":null}`),
		Metadata:   json.RawMessage(`{"cellId":"c1"}`),
		Content:    json.RawMessage(`{"code":"1+1"}`),
		Buffers:    [][]byte{{1, 2, 3}},
	}
	frames, err := encodeMessage(key, in)
	if err != nil {
		t.Fatal(err)
	}
	if string(frames[2]) != wireDelimiter || len(frames) != 2+6+1 {
		t.Fatalf("unexpected framing: %q", frames)
	}
	out, err := decodeMessage(key, frames)
	if err != nil {
		t.Fatal(err)
	}
	if out.Header != in.Header || out.Parent.MsgID != "parent" || out.Parent.MsgType != "input_request" {
		t.Fatalf("headers differ: %+v %+v", out.Header, out.Parent)
	}
	if !bytes.Equal(out.RawParent, in.RawParent) || !bytes.Equal(out.Content, in.Content) || !bytes.Equal(out.Metadata, in.Metadata) {
		t.Fatal("frames changed in the round trip")
	}
	if len(out.Identities) != 2 || len(out.Buffers) != 1 || out.Buffers[0][2] != 3 {
		t.Fatalf("identities or buffers lost: %q %q", out.Identities, out.Buffers)
	}
	if in.Header.Version != "5.3" || in.Header.Username != "crude" || len(in.Header.MsgID) != 36 {
		t.Fatalf("header defaults: %+v", in.Header)
	}

	empty, err := encodeMessage(key, message{Header: newHeader("s", "", "kernel_info_request")})
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{3, 4, 5} {
		if string(empty[i]) != "{}" {
			t.Fatalf("frame %d = %q, want {}", i, empty[i])
		}
	}
}

func TestWireRejectsBadMessages(t *testing.T) {
	key := []byte("secret")
	frames, _ := encodeMessage(key, message{Header: newHeader("s", "", "status"), Content: json.RawMessage(`{"execution_state":"idle"}`)})
	tampered := append([][]byte(nil), frames...)
	tampered[5] = []byte(`{"execution_state":"busy"}`)
	if _, err := decodeMessage(key, tampered); !errors.Is(err, errBadSignature) {
		t.Fatalf("tampered content: err = %v", err)
	}
	if _, err := decodeMessage([]byte("wrong"), frames); !errors.Is(err, errBadSignature) {
		t.Fatalf("wrong key: err = %v", err)
	}
	if _, err := decodeMessage(key, frames[:4]); err == nil {
		t.Fatal("short message accepted")
	}
	if _, err := decodeMessage(key, frames[1:]); err == nil {
		t.Fatal("message without delimiter accepted")
	}
}
