package parser

import (
	"go/ast"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMethod_parseCommentsIdempotencyKey(t *testing.T) {
	tests := []struct {
		name       string
		comments   []string
		hasContext bool
		want       bool
		wantArgs   []string // descriptions of arguments idempotencyKey and id
		wantErr    bool
	}{
		{
			name:       "annotation marks the method",
			comments:   []string{"//zenrpc:idempotencyKey"},
			hasContext: true,
			want:       true,
			wantArgs:   []string{"", ""},
		},
		{
			name:       "text after annotation is ignored and does not describe the argument",
			comments:   []string{"//zenrpc:idempotencyKey retry is safe"},
			hasContext: true,
			want:       true,
			wantArgs:   []string{"", ""},
		},
		{
			name:       "annotation does not break other comments",
			comments:   []string{"//zenrpc:id person id", "//zenrpc:idempotencyKey"},
			hasContext: true,
			want:       true,
			wantArgs:   []string{"", "person id"},
		},
		{
			name:     "method without annotation",
			comments: []string{"//zenrpc:id person id"},
			want:     false,
			wantArgs: []string{"", "person id"},
		},
		{
			name:     "annotation is case sensitive",
			comments: []string{"//zenrpc:idempotencykey"},
			want:     false,
			wantArgs: []string{"", ""},
		},
		{
			name:     "method without context.Context can not read the key",
			comments: []string{"//zenrpc:idempotencyKey"},
			wantErr:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &Method{
				Name:          "Save",
				HasContext:    tt.hasContext,
				Args:          []Arg{{Name: "idempotencyKey"}, {Name: "id"}},
				DefaultValues: map[string]DefaultValue{},
				SMDReturn:     &SMDReturn{},
			}

			doc := &ast.CommentGroup{}
			for _, c := range tt.comments {
				doc.List = append(doc.List, &ast.Comment{Text: c})
			}

			err := m.parseComments(doc, nil)
			if tt.wantErr {
				require.EqualError(t, err, "method Save is marked with //zenrpc:idempotencyKey but has no context.Context argument to read the key")
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.want, m.IdempotencyKey)
			assert.Equal(t, tt.wantArgs, []string{m.Args[0].Description, m.Args[1].Description})
		})
	}
}
