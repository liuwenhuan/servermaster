package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestAIChatImagesKeptAndDeletedWithChat(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "v.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, id := range []string{"c1", "c2"} {
		if err := s.SaveAIChat(ctx, qhisChat(id, "all", 0, "t", "", now)); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveAIChatImage(ctx, id, "h1", "image/png", []byte("png")); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveAIChatImage(ctx, id, "h1", "image/png", []byte("again")); err != nil { // written once
			t.Fatal(err)
		}
	}
	// Saving the conversation again keeps its pictures.
	if err := s.SaveAIChat(ctx, qhisChat("c1", "all", 0, "t2", "", now)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	im, err := s.AIChatImages(ctx, "c1")
	if err != nil || len(im) != 1 || string(im["h1"].Data) != "png" || im["h1"].MIME != "image/png" {
		t.Fatalf("%v %+v", err, im)
	}
	if err := s.DeleteAIChat(ctx, "c1"); err != nil {
		t.Fatal(err)
	}
	if im, _ := s.AIChatImages(ctx, "c1"); len(im) != 0 {
		t.Fatal("pictures outlived their conversation")
	}
	if err := s.ClearAIChats(ctx); err != nil {
		t.Fatal(err)
	}
	if im, _ := s.AIChatImages(ctx, "c2"); len(im) != 0 {
		t.Fatal("pictures outlived clearing")
	}
}
