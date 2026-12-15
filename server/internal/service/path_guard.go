package service

import (
	"path/filepath"
	"strings"

	"github.com/gogf/gf/v2/errors/gerror"
)

// safeJoin 校验并拼接根目录与相对路径，彻底阻断 "../" 等路径穿越攻击。
// 所有用户文件（数据集、日志、训练产物）的磁盘读写统一复用本方法。
func safeJoin(rootDir, relPath string) (string, error) {
	cleanRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return "", gerror.Wrap(err, "解析存储根目录失败")
	}
	cleanedRel := filepath.Clean(strings.TrimPrefix(relPath, "/"))
	if cleanedRel == "." || cleanedRel == ".." || strings.HasPrefix(cleanedRel, ".."+string(filepath.Separator)) {
		return "", gerror.New("非法相对路径")
	}
	target := filepath.Join(cleanRoot, cleanedRel)
	relCheck, err := filepath.Rel(cleanRoot, target)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", gerror.New("目标路径越出允许目录范围")
	}
	return target, nil
}
