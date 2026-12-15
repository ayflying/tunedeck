package dbmigrate

import (
	"context"
	_ "embed"
	"os"
	"strings"
	"time"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/frame/g"
)

//go:embed 001_init.sql
var initSQL string

// WaitAndMigrate 配置数据库连接、等待 PostgreSQL 就绪并执行幂等初始化建表。
// 容器编排一键启动时，支持通过 TUNEDECK_DATABASE_LINK 环境变量直接注入连接串，无需修改配置文件。
func WaitAndMigrate(ctx context.Context) error {
	if envLink := strings.TrimSpace(os.Getenv("TUNEDECK_DATABASE_LINK")); envLink != "" {
		gdb.SetConfigGroup(gdb.DefaultGroupName, gdb.ConfigGroup{
			gdb.ConfigNode{
				Type: "pgsql",
				Link: envLink,
			},
		})
	}

	var lastErr error
	for attempt := 1; attempt <= 20; attempt++ {
		if err := g.DB().PingMaster(); err == nil {
			lastErr = nil
			break
		} else {
			lastErr = err
			g.Log().Warningf(ctx, "等待 PostgreSQL 就绪 (%d/20): %v", attempt, err)
			select {
			case <-ctx.Done():
				return gerror.Wrap(ctx.Err(), "等待数据库就绪被取消")
			case <-time.After(2 * time.Second):
			}
		}
	}
	if lastErr != nil {
		return gerror.Wrap(lastErr, "连接 PostgreSQL 失败")
	}

	// 按分号拆分独立 DDL 执行，确保报错能精确定位到具体语句。
	statements := strings.Split(initSQL, ";")
	for _, raw := range statements {
		stmt := strings.TrimSpace(raw)
		if stmt == "" {
			continue
		}
		if _, err := g.DB().Exec(ctx, stmt); err != nil {
			return gerror.Wrapf(err, "执行初始化建表语句失败: %s", stmt)
		}
	}
	g.Log().Info(ctx, "PostgreSQL 表结构检查与初始化完成")
	return nil
}
