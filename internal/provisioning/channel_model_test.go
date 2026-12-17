package provisioning_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
)

func TestChannel_Validate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		channel provisioning.Channel

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "valid",
			channel: provisioning.Channel{
				Name: "one",
			},

			assertErr: require.NoError,
		},
		{
			name: "error - empty name",
			channel: provisioning.Channel{
				Name: "", // empty name is invalid
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := tc.channel.Validate()

			tc.assertErr(t, err)
		})
	}
}

func TestChannel_ValidateCreate(t *testing.T) {
	t.Parallel()

	assertValidationErr := func(tt require.TestingT, err error, a ...any) {
		var verr domain.ErrValidation
		require.ErrorAs(tt, err, &verr, a...)
	}

	tests := []struct {
		name        string
		channelName string

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:        "valid",
			channelName: "stable",

			assertErr: require.NoError,
		},
		{
			name:        "valid - all allowed characters",
			channelName: "0Az.a_Z-9",

			assertErr: require.NoError,
		},
		{
			name:        "valid - 63 characters",
			channelName: strings.Repeat("a", 63),

			assertErr: require.NoError,
		},
		{
			name:        "error - empty name",
			channelName: "",

			assertErr: assertValidationErr,
		},
		{
			name:        "error - 64 characters",
			channelName: strings.Repeat("a", 64),

			assertErr: assertValidationErr,
		},
		{
			name:        "error - starts with dot",
			channelName: ".stable",

			assertErr: assertValidationErr,
		},
		{
			name:        "error - dot dot",
			channelName: "..",

			assertErr: assertValidationErr,
		},
		{
			name:        "error - starts with dash",
			channelName: "-stable",

			assertErr: assertValidationErr,
		},
		{
			name:        "error - slash",
			channelName: "a/b",

			assertErr: assertValidationErr,
		},
		{
			name:        "error - space",
			channelName: "a b",

			assertErr: assertValidationErr,
		},
		{
			name:        "error - question mark",
			channelName: "a?b",

			assertErr: assertValidationErr,
		},
		{
			name:        "error - percent",
			channelName: "a%20b",

			assertErr: assertValidationErr,
		},
		{
			name:        "error - non ASCII letter",
			channelName: "stäble",

			assertErr: assertValidationErr,
		},
		{
			name:        "error - reserved name",
			channelName: "create",

			assertErr: assertValidationErr,
		},
		{
			name:        "error - reserved name with different case",
			channelName: "CreatE",

			assertErr: assertValidationErr,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			channel := provisioning.Channel{
				Name: tc.channelName,
			}

			err := channel.ValidateCreate()

			tc.assertErr(t, err)
		})
	}
}
