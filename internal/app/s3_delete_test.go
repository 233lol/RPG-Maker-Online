package app

import (
	"context"
	"strings"
	"testing"
)

func TestS3DeleteObjectsSurfacesPerKeyErrors(t *testing.T) {
	fake, srv := newFakeS3(t, "test-bucket")
	cfg := Config{
		S3Endpoint: srv.URL, S3Region: "garage", S3Bucket: "test-bucket", S3Prefix: "rmo/games",
		S3AccessKey: "test-access", S3SecretKey: "test-secret", S3PathStyle: true,
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		t.Fatal(err)
	}
	fake.put("a.bin", []byte("a"))
	fake.put("b.bin", []byte("b"))
	fake.deleteErrors["b.bin"] = "AccessDenied"
	err = svc.DeleteObjects(context.Background(), "test-bucket", []string{"a.bin", "b.bin"})
	if err == nil {
		t.Fatal("DeleteObjects hid per-key failure")
	}
	if !strings.Contains(err.Error(), "b.bin") || !strings.Contains(err.Error(), "AccessDenied") {
		t.Fatalf("DeleteObjects error = %v, want key and code", err)
	}
	if _, ok := fake.get("a.bin"); ok {
		t.Fatal("successful key was not deleted")
	}
	if _, ok := fake.get("b.bin"); !ok {
		t.Fatal("failed key should remain present")
	}
}
