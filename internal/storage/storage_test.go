package storage

import (
	"bytes"
	"context"
	"testing"
)

func TestLocalStoreIsolationAndPrefixDelete(t *testing.T) {
	dir := t.TempDir()
	st, err := NewLocalStore(dir, "https://media.chaguzi.app")
	if err != nil {
		t.Fatalf("NewLocalStore failed: %v", err)
	}

	ctx := context.Background()
	if err := st.Put(ctx, "../escape.txt", []byte("bad"), "text/plain"); err == nil {
		t.Fatal("expected path traversal to be blocked")
	}

	key := "tenants/t1/elections/e1/candidates/c1.jpg"
	payload := []byte("jpegbytes")
	if err := st.Put(ctx, key, payload, "image/jpeg"); err != nil {
		t.Fatalf("Put failed: %v", err)
	}
	got, err := st.Get(ctx, key)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("Get mismatch: err=%v", err)
	}
	if u := st.PublicURL(key); u != "https://media.chaguzi.app/"+key {
		t.Fatalf("unexpected public url: %s", u)
	}
	if err := st.DeletePrefix(ctx, "tenants/t1"); err != nil {
		t.Fatalf("DeletePrefix failed: %v", err)
	}
	if _, err := st.Get(ctx, key); err == nil {
		t.Fatal("expected deleted object to be gone")
	}
}
