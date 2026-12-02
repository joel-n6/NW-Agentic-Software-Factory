package control

import (
	"context"
	"errors"
	"net"
	"syscall"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"go.temporal.io/api/workflowservice/v1"
	"google.golang.org/grpc"
)

type loopbackWorkflowService struct {
	workflowservice.UnimplementedWorkflowServiceServer
}

func (loopbackWorkflowService) GetSystemInfo(context.Context, *workflowservice.GetSystemInfoRequest) (*workflowservice.GetSystemInfoResponse, error) {
	return &workflowservice.GetSystemInfoResponse{}, nil
}

func TestTemporalDialLoopback(t *testing.T) {
	for _, family := range []struct{ network, address string }{
		{"tcp4", "127.0.0.1"}, {"tcp6", "::1"},
	} {
		t.Run(family.network, func(t *testing.T) {
			socket, err := net.Listen(family.network, net.JoinHostPort(family.address, "0"))
			if family.network == "tcp6" && (errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL)) {
				t.Skip("IPv6 loopback is unavailable")
			}
			if err != nil {
				t.Fatal(err)
			}
			server := grpc.NewServer()
			workflowservice.RegisterWorkflowServiceServer(server, loopbackWorkflowService{})
			go func() { _ = server.Serve(socket) }()
			defer server.Stop()
			_, portString, err := net.SplitHostPort(socket.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			for _, host := range []string{family.address, "localhost"} {
				t.Run(host, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
					defer cancel()
					c, err := dialTemporal(ctx, contracts.Enrollment{TemporalAddress: net.JoinHostPort(host, portString)})
					if err != nil {
						t.Fatal(err)
					}
					defer c.Close()
					if _, err := c.WorkflowService().GetSystemInfo(ctx, &workflowservice.GetSystemInfoRequest{}); err != nil {
						t.Fatal(err)
					}
				})
			}
		})
	}
}
