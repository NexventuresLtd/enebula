package main

import (
	"testing"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/config"
)

func TestRedisClient_UnparsableURL(t *testing.T) {
	quiet := zerolog.Nop()
	bad := "not a redis url :secret@"

	_, err := redisClient(config.Config{Env: "production", RedisURL: bad}, quiet)
	require.Error(t, err, "production refuses to start without a usable Redis URL")
	assert.NotContains(t, err.Error(), "secret")

	rdb, err := redisClient(config.Config{Env: "development", RedisURL: bad}, quiet)
	assert.NoError(t, err, "development continues without Redis")
	assert.Nil(t, rdb)

	rdb, err = redisClient(config.Config{Env: "production", RedisURL: "redis://127.0.0.1:6379/7"}, quiet)
	require.NoError(t, err)
	require.NotNil(t, rdb)
	assert.Equal(t, 7, rdb.Options().DB)
	_ = rdb.Close()
}
