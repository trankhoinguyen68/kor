package main

import (
	"context"
	"net"
	"testing"
	"time"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type openListen struct {
	pb.UnimplementedFirestoreServer
	started chan struct{}
}

func (o openListen) Listen(s pb.Firestore_ListenServer) error {
	close(o.started)
	<-s.Context().Done()
	return s.Context().Err()
}

// A listener that stays connected must not keep kord from stopping.
func TestStopServerEndsOpenListeners(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := openListen{started: make(chan struct{})}
	g := grpc.NewServer()
	pb.RegisterFirestoreServer(g, srv)
	go func() { _ = g.Serve(lis) }()

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := pb.NewFirestoreClient(conn).Listen(context.Background()); err != nil {
		t.Fatal(err)
	}
	<-srv.started

	done := make(chan struct{})
	go func() { stopServer(g, 50*time.Millisecond); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		g.Stop()
		t.Fatal("the server waited for an open listener")
	}
}
