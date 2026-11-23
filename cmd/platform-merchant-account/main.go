// platform-merchant-account 由平台操作者在内网为入驻申请人登记账号。
package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant/merchantservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

func main() {
	env := config.FromOS()
	addr := env.String("MERCHANT_SERVICE_ADDR", "merchant:8889")
	phone := env.Required("MERCHANT_ENROLL_PHONE")
	name := env.Required("MERCHANT_ENROLL_NAME")
	password := env.Secret("MERCHANT_ENROLL_PASSWORD")
	if err := env.Err(); err != nil {
		slog.Error("入驻账号配置无效", "err", err)
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := merchantservice.MustNewClient("merchant", rpc.ClientOptions(addr, 4*time.Second)...)
	accountID, err := client.CreateStaffAccount(ctx, &merchant.CreateStaffAccountReq{Phone: phone, Name: &name, Password: string(password)})
	if err != nil {
		slog.Error("登记入驻账号失败", "err", err)
		os.Exit(1)
	}
	slog.Info("入驻账号登记完成", "account_id", accountID)
}
