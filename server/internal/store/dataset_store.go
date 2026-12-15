package store

import (
	"context"

	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/frame/g"

	"tunedeck/server/internal/model"
)

// DatasetStore 封装数据集元数据表的 PostgreSQL 访问。
// 所有读/删方法均强制携带 user_id 条件，在数据层彻底杜绝跨用户越权访问。
type DatasetStore struct{}

func NewDatasetStore() *DatasetStore {
	return &DatasetStore{}
}

// Create 保存一条属于指定用户的新数据集记录。
func (s *DatasetStore) Create(ctx context.Context, ds *model.Dataset) (*model.Dataset, error) {
	rec, err := g.DB().GetOne(
		ctx,
		`INSERT INTO td_datasets
		 (id, user_id, name, filename, format, sample_count, size_bytes, rel_path, preview_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		 RETURNING id, user_id, name, filename, format, sample_count, size_bytes, rel_path, preview_json, created_at, updated_at`,
		ds.ID, ds.UserID, ds.Name, ds.Filename, ds.Format, ds.SampleCount, ds.SizeBytes, ds.RelPath, ds.PreviewJSON,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "保存数据集记录失败")
	}
	var out model.Dataset
	if err = rec.Struct(&out); err != nil {
		return nil, gerror.Wrap(err, "解析数据集记录失败")
	}
	return &out, nil
}

// ListByUser 返回指定用户名下的全部数据集（按创建时间倒序）。
func (s *DatasetStore) ListByUser(ctx context.Context, userID int64) ([]*model.Dataset, error) {
	rows, err := g.DB().GetAll(
		ctx,
		`SELECT id, user_id, name, filename, format, sample_count, size_bytes, rel_path, preview_json, created_at, updated_at
		 FROM td_datasets
		 WHERE user_id = ?
		 ORDER BY created_at DESC`,
		userID,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "查询用户数据集列表失败")
	}
	list := make([]*model.Dataset, 0, len(rows))
	for _, r := range rows {
		var item model.Dataset
		if err = r.Struct(&item); err != nil {
			return nil, gerror.Wrap(err, "解析数据集条目失败")
		}
		list = append(list, &item)
	}
	return list, nil
}

// GetByIDForUser 按 ID + userID 精确查询单条数据集，非本人数据返回 (nil, nil)。
func (s *DatasetStore) GetByIDForUser(ctx context.Context, id string, userID int64) (*model.Dataset, error) {
	rec, err := g.DB().GetOne(
		ctx,
		`SELECT id, user_id, name, filename, format, sample_count, size_bytes, rel_path, preview_json, created_at, updated_at
		 FROM td_datasets
		 WHERE id = ? AND user_id = ?`,
		id, userID,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "查询数据集详情失败")
	}
	if rec.IsEmpty() {
		return nil, nil
	}
	var item model.Dataset
	if err = rec.Struct(&item); err != nil {
		return nil, gerror.Wrap(err, "解析数据集详情失败")
	}
	return &item, nil
}

// DeleteForUser 删除属于指定用户的数据集记录，并返回是否命中。
func (s *DatasetStore) DeleteForUser(ctx context.Context, id string, userID int64) (bool, error) {
	res, err := g.DB().Exec(
		ctx,
		`DELETE FROM td_datasets WHERE id = ? AND user_id = ?`,
		id, userID,
	)
	if err != nil {
		return false, gerror.Wrap(err, "删除数据集记录失败")
	}
	affected, _ := res.RowsAffected()
	return affected > 0, nil
}
