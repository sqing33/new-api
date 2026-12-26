package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnlimitedWalletSettlementLeavesBalanceAndCacheUnchanged(t *testing.T) {
	for _, batch := range []bool{false, true} {
		name := "direct"
		if batch {
			name = "batch"
		}
		t.Run(name, func(t *testing.T) {
			truncateTables(t)
			resetBatchUpdateTestState(t)
			useUserCacheMiniRedis(t)
			common.BatchUpdateEnabled = batch

			user := createReserveTestUser(t, common.UnlimitedQuota)
			token := Token{
				UserId:      user.Id,
				Key:         "unlimited-settle-" + common.GetRandomString(8),
				Name:        "unlimited-settle",
				Status:      common.TokenStatusEnabled,
				ExpiredTime: -1,
				RemainQuota: 100,
			}
			require.NoError(t, token.Insert())
			require.NoError(t, populateUserCache(user))
			_, err := cacheInitToken(token)
			require.NoError(t, err)

			reserved, err := TryReserveUserQuota(user.Id, 20)
			require.NoError(t, err)
			assert.True(t, reserved, "unlimited wallet must not be rejected on reserve")

			// Charge: wallet unchanged, token settled.
			require.NoError(t, SettleWalletQuota(user.Id, 30, &SettlementToken{ID: token.Id, Key: token.Key}))
			assert.Equal(t, common.UnlimitedQuota, getUserQuotaFromDB(t, user.Id))

			batchUpdateMu.Lock()
			_, queued := batchUpdateStores[batchRow{BatchUpdateTypeUserQuota, user.Id}]
			batchUpdateMu.Unlock()
			assert.False(t, queued, "unlimited wallet must not enqueue a wallet adjustment")

			if batch {
				require.NoError(t, batchUpdate())
				assert.Equal(t, common.UnlimitedQuota, getUserQuotaFromDB(t, user.Id))
			}
			reloadedToken := getTokenFromDB(t, token.Id)
			assert.Equal(t, 70, reloadedToken.RemainQuota)
			assert.Equal(t, 30, reloadedToken.UsedQuota)
			cachedToken, err := cacheGetTokenByKey(token.Key)
			require.NoError(t, err)
			assert.Equal(t, 70, cachedToken.RemainQuota)
			assert.Equal(t, 30, cachedToken.UsedQuota)
			cachedUser, err := cacheGetUserBase(user.Id)
			require.NoError(t, err)
			assert.Equal(t, common.UnlimitedQuota, cachedUser.Quota)

			// Refund: wallet unchanged, token refunded.
			require.NoError(t, SettleWalletQuota(user.Id, -10, &SettlementToken{ID: token.Id, Key: token.Key}))
			assert.Equal(t, common.UnlimitedQuota, getUserQuotaFromDB(t, user.Id))
			batchUpdateMu.Lock()
			_, queued = batchUpdateStores[batchRow{BatchUpdateTypeUserQuota, user.Id}]
			batchUpdateMu.Unlock()
			assert.False(t, queued, "unlimited wallet must not enqueue a wallet refund")
			if batch {
				require.NoError(t, batchUpdate())
				assert.Equal(t, common.UnlimitedQuota, getUserQuotaFromDB(t, user.Id))
			}
			reloadedToken = getTokenFromDB(t, token.Id)
			assert.Equal(t, 80, reloadedToken.RemainQuota)
			assert.Equal(t, 20, reloadedToken.UsedQuota)
			cachedUser, err = cacheGetUserBase(user.Id)
			require.NoError(t, err)
			assert.Equal(t, common.UnlimitedQuota, cachedUser.Quota)

			// Wallet-only refund without a token is a no-op as well.
			require.NoError(t, SettleWalletQuota(user.Id, -5, nil))
			if batch {
				require.NoError(t, batchUpdate())
			}
			assert.Equal(t, common.UnlimitedQuota, getUserQuotaFromDB(t, user.Id))
			cachedUser, err = cacheGetUserBase(user.Id)
			require.NoError(t, err)
			assert.Equal(t, common.UnlimitedQuota, cachedUser.Quota)
		})
	}
}
