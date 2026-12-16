package catalog

import (
	"bytes"
	"context"
	"testing"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/stretchr/testify/assert"
)

type contractCase struct {
	name string
	run  func(t *testing.T, svc MeetingService, id identity.Identity)
}

var contractCases = []contractCase{
	{
		name: "Me returns same id for one identity",
		run: func(t *testing.T, svc MeetingService, id identity.Identity) {
			ctx := context.Background()
			u1, err := svc.Me(ctx, id)
			assert.NoError(t, err)
			u2, err := svc.Me(ctx, id)
			assert.NoError(t, err)
			assert.Equal(t, u1.ID, u2.ID)
		},
	},
	{
		name: "Create sets file name to title if title is empty",
		run: func(t *testing.T, svc MeetingService, id identity.Identity) {
			m, err := svc.Create(context.Background(), id, Upload{
				Filename: "call.ogg",
				Part:     -1,
				Body:     bytes.NewReader([]byte("audio")),
			})
			assert.NoError(t, err)
			assert.Equal(t, "call.ogg", m.Title)
		},
	},
	{
		name: "Create puts first file to position 0 ",
		run: func(t *testing.T, svc MeetingService, id identity.Identity) {
			m, err := svc.Create(context.Background(), id, Upload{
				Filename: "call.ogg",
				Part:     -1,
				Body:     bytes.NewReader([]byte("audio")),
			})
			assert.NoError(t, err)
			assert.Len(t, m.Files, 1)
			assert.Equal(t, 0, m.Files[0].Position)
		},
	},
	{
		name: "Create make meeting with status created",
		run: func(t *testing.T, svc MeetingService, id identity.Identity) {
			m, err := svc.Create(context.Background(), id, Upload{
				Filename: "call.ogg",
				Part:     -1,
				Body:     bytes.NewReader([]byte("audio")),
			})
			assert.NoError(t, err)
			assert.Equal(t, string(domain.StatusCreated), m.Status)
		},
	},
	{
		name: "Add if Part < 0 takes position max+1",
		run: func(t *testing.T, svc MeetingService, id identity.Identity) {
			ctx := context.Background()
			m, err := svc.Create(ctx, id, Upload{
				Filename: "part0.ogg",
				Part:     -1,
				Body:     bytes.NewReader([]byte("part 1")),
			})
			assert.NoError(t, err)
			assert.Len(t, m.Files, 1)
			assert.Equal(t, 0, m.Files[0].Position)

			var added domain.MeetingFile
			m, added, err = svc.Add(ctx, id, m.ID, Upload{
				Filename: "part2.ogg",
				Part:     2,
				Body:     bytes.NewReader([]byte("part 2")),
			})
			assert.NoError(t, err)
			assert.Equal(t, 2, added.Position)
			assert.Len(t, m.Files, 2)
			assert.Equal(t, 2, m.Files[1].Position)

			m, _, err = svc.Add(ctx, id, m.ID, Upload{
				Filename: "part3.ogg",
				Part:     -1,
				Body:     bytes.NewReader([]byte("part 3")),
			})
			assert.NoError(t, err)
			assert.Len(t, m.Files, 3)
			assert.Equal(t, 3, m.Files[2].Position)
		},
	},
	{
		name: "Add declines request with file with same checksum",
		run: func(t *testing.T, svc MeetingService, id identity.Identity) {
			ctx := context.Background()
			m, err := svc.Create(ctx, id, Upload{
				Filename: "part0.ogg",
				Part:     -1,
				Body:     bytes.NewReader([]byte("part 1")),
			})
			assert.NoError(t, err)
			_, _, err = svc.Add(ctx, id, m.ID, Upload{
				Filename: "part2.ogg",
				Part:     2,
				Body:     bytes.NewReader([]byte("part 1")),
			})
			var fault *api.Fault
			assert.ErrorAs(t, err, &fault)
			assert.Equal(t, "duplicate_file", fault.Code)
		},
	},
	{
		name: "Add declines already taken position",
		run: func(t *testing.T, svc MeetingService, id identity.Identity) {
			ctx := context.Background()
			m, err := svc.Create(ctx, id, Upload{
				Filename: "part0.ogg",
				Part:     -1,
				Body:     bytes.NewReader([]byte("part 1")),
			})
			assert.NoError(t, err)
			_, _, err = svc.Add(ctx, id, m.ID, Upload{
				Filename: "part2.ogg",
				Part:     0,
				Body:     bytes.NewReader([]byte("part 2")),
			})
			var fault *api.Fault
			assert.ErrorAs(t, err, &fault)
			assert.Equal(t, "position_taken", fault.Code)
		},
	},
	{
		name: "Create declines wrong checksum",
		run: func(t *testing.T, svc MeetingService, id identity.Identity) {
			ctx := context.Background()
			_, err := svc.Create(ctx, id, Upload{
				Filename: "part0.ogg",
				Checksum: "000000000000000000000000000000000",
				Body:     bytes.NewReader([]byte("part 1")),
			})
			var fault *api.Fault
			assert.ErrorAs(t, err, &fault)
			assert.Equal(t, "checksum_mismatch", fault.Code)
			assert.Equal(t, 400, fault.Status())
		},
	},
	{
		name: "Get do not response with not user's meeting",
		run: func(t *testing.T, svc MeetingService, id identity.Identity) {
			ctx := context.Background()
			m, err := svc.Create(ctx, id, Upload{
				Filename: "part0.ogg",
				Part:     -1,
				Body:     bytes.NewReader([]byte("part 1")),
			})
			assert.NoError(t, err)

			stranger := identity.Identity{Source: id.Source, ExternalID: "stranger"}

			_, err = svc.Get(ctx, stranger, m.ID)
			var fault *api.Fault
			assert.ErrorAs(t, err, &fault)
			assert.Equal(t, "not_found", fault.Code)
		},
	},
	{
		name: "Retry dont work with meeting not in status failed",
		run: func(t *testing.T, svc MeetingService, id identity.Identity) {
			ctx := context.Background()
			m, err := svc.Create(ctx, id, Upload{
				Filename: "part0.ogg",
				Part:     -1,
				Body:     bytes.NewReader([]byte("part 1")),
			})
			assert.NoError(t, err)

			err = svc.Retry(ctx, id, m.ID)
			var fault *api.Fault
			assert.ErrorAs(t, err, &fault)
			assert.Equal(t, "retry_not_allowed", fault.Code)
		},
	},
	{
		name: "Delete really delete meeting",
		run: func(t *testing.T, svc MeetingService, id identity.Identity) {
			ctx := context.Background()
			m, err := svc.Create(ctx, id, Upload{
				Filename: "part0.ogg",
				Part:     -1,
				Body:     bytes.NewReader([]byte("part 1")),
			})
			assert.NoError(t, err)

			assert.NoError(t, svc.Delete(ctx, id, m.ID))
			_, err = svc.Get(ctx, id, m.ID)
			var fault *api.Fault
			assert.ErrorAs(t, err, &fault)
			assert.Equal(t, "not_found", fault.Code)
		},
	},
}

func runContract(t *testing.T, build func(t *testing.T) MeetingService) {
	for _, tc := range contractCases {
		t.Run(tc.name, func(t *testing.T) {
			svc := build(t)
			id := identity.Identity{Source: "cli", ExternalID: t.Name()}
			tc.run(t, svc, id)
		})
	}
}

func TestContract_MemotyMeetingService(t *testing.T) {
	runContract(t, func(t *testing.T) MeetingService {
		return NewMemoryMeetingService(newMemoryFileStore(), logger.New())
	})
}
