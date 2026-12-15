package main

import (
	_ "github.com/gogf/gf/contrib/drivers/pgsql/v2"

	_ "tunedeck/server/internal/packed"

	"github.com/gogf/gf/v2/os/gctx"

	"tunedeck/server/internal/cmd"
)

func main() {
	cmd.Main.Run(gctx.GetInitCtx())
}
