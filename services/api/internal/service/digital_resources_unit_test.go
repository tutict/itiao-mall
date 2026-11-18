package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/repo"
)

func TestConsumeMalformedDownloadTicketDoesNotRequireDatabase(t *testing.T) {
	for _, ticket := range []string{"", "too-short", strings.Repeat("x", 65)} {
		t.Run(fmt.Sprintf("length-%d", len(ticket)), func(t *testing.T) {
			service := &Service{}
			if _, err := service.ConsumeResourceDownloadTicket(context.Background(), ticket); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("ConsumeResourceDownloadTicket(%q) error = %v, want ErrNotFound", ticket, err)
			}
		})
	}
}

type uploadResponseFailureDB struct{ repo.DBTX }

func (uploadResponseFailureDB) QueryRow(context.Context, string, ...interface{}) pgx.Row {
	return uploadResponseFailureRow{}
}

type uploadResponseFailureRow struct{}

func (uploadResponseFailureRow) Scan(...any) error { return context.Canceled }

func TestUploadResponseFailureDoesNotCommitObjectReference(t *testing.T) {
	committed := false
	_, err := finishResourceUpload(context.Background(), repo.New(uploadResponseFailureDB{}),
		func(context.Context) error { committed = true; return nil }, "merchant", "resource", nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("response read failure = %v, want context cancellation", err)
	}
	if committed {
		t.Fatal("upload committed before response loading failed; handler cleanup would delete an object still referenced by the database")
	}
}
