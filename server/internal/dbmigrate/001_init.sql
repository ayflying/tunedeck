-- TuneDeck PostgreSQL 初始化表结构（幂等，可重复执行）
-- 所有业务数据表（数据集、训练任务）均强绑定 user_id，实现严格的用户数据隔离。

CREATE TABLE IF NOT EXISTS td_users (
    id            BIGSERIAL PRIMARY KEY,
    username      VARCHAR(64)  NOT NULL UNIQUE,
    display_name  VARCHAR(128) NOT NULL DEFAULT '',
    password_hash TEXT         NOT NULL,
    role          VARCHAR(16)  NOT NULL DEFAULT 'user',
    created_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS td_sessions (
    token_hash VARCHAR(64) PRIMARY KEY,
    user_id    BIGINT      NOT NULL REFERENCES td_users(id) ON DELETE CASCADE,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_td_sessions_user_id ON td_sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_td_sessions_expires_at ON td_sessions(expires_at);

CREATE TABLE IF NOT EXISTS td_datasets (
    id           VARCHAR(36)  PRIMARY KEY,
    user_id      BIGINT       NOT NULL REFERENCES td_users(id) ON DELETE CASCADE,
    name         VARCHAR(128) NOT NULL,
    filename     VARCHAR(255) NOT NULL,
    format       VARCHAR(32)  NOT NULL DEFAULT 'messages',
    sample_count INT          NOT NULL DEFAULT 0,
    size_bytes   BIGINT       NOT NULL DEFAULT 0,
    rel_path     TEXT         NOT NULL,
    preview_json TEXT         NOT NULL DEFAULT '[]',
    created_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_td_datasets_user_created ON td_datasets(user_id, created_at DESC);

-- 数据集样本原文指纹溯源表：
-- 1) 采集前按 (user_id, stage, source_hash) 快速识别并跳过历史已处理切片，直接节省 AI Token；
-- 2) 合并数据集时按原文指纹分组去重，即使 AI 润色措辞不同也能稳定消重并继承到合并后的新数据集；
-- 3) 外键级联删除：删除旧数据集时自动清理其指纹记录，删旧重采不受阻碍。
CREATE TABLE IF NOT EXISTS td_dataset_sample_sources (
    dataset_id  VARCHAR(36) NOT NULL REFERENCES td_datasets(id) ON DELETE CASCADE,
    user_id     BIGINT      NOT NULL REFERENCES td_users(id) ON DELETE CASCADE,
    stage       VARCHAR(16) NOT NULL DEFAULT 'sft',
    line_no     INT         NOT NULL,
    source_hash VARCHAR(64) NOT NULL DEFAULT '',
    sample_hash VARCHAR(64) NOT NULL DEFAULT '',
    source_path TEXT        NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (dataset_id, line_no)
);

CREATE INDEX IF NOT EXISTS idx_td_ds_sources_user_stage_hash
    ON td_dataset_sample_sources(user_id, stage, source_hash)
    WHERE source_hash <> '';

CREATE TABLE IF NOT EXISTS td_train_jobs (
    id               VARCHAR(36)  PRIMARY KEY,
    user_id          BIGINT       NOT NULL REFERENCES td_users(id) ON DELETE CASCADE,
    name             VARCHAR(128) NOT NULL,
    model_name       VARCHAR(255) NOT NULL,
    model_path       TEXT         NOT NULL,
    dataset_id       VARCHAR(36)  REFERENCES td_datasets(id) ON DELETE SET NULL,
    dataset_name     VARCHAR(128) NOT NULL,
    stage            VARCHAR(32)  NOT NULL DEFAULT 'sft',
    finetuning_type  VARCHAR(32)  NOT NULL DEFAULT 'lora',
    template         VARCHAR(64)  NOT NULL DEFAULT 'qwen3',
    hyperparams_json TEXT         NOT NULL DEFAULT '{}',
    status           VARCHAR(32)  NOT NULL DEFAULT 'queued',
    progress         DOUBLE PRECISION NOT NULL DEFAULT 0,
    current_step     INT          NOT NULL DEFAULT 0,
    total_steps      INT          NOT NULL DEFAULT 0,
    current_loss     DOUBLE PRECISION NOT NULL DEFAULT 0,
    output_rel_dir   TEXT         NOT NULL,
    log_rel_path     TEXT         NOT NULL,
    error_message    TEXT         NOT NULL DEFAULT '',
    started_at       TIMESTAMPTZ,
    finished_at      TIMESTAMPTZ,
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_td_train_jobs_user_created ON td_train_jobs(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_td_train_jobs_status ON td_train_jobs(status);

-- 兼容旧库平滑增量字段：记录两阶段接续微调（例如 PT -> SFT）的来源任务 ID、断点续训标记以及多数据集联合训练 ID 列表
ALTER TABLE td_train_jobs ADD COLUMN IF NOT EXISTS resume_job_id VARCHAR(36) NOT NULL DEFAULT '';
ALTER TABLE td_train_jobs ADD COLUMN IF NOT EXISTS resume_from_checkpoint BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE td_train_jobs ADD COLUMN IF NOT EXISTS dataset_ids_json TEXT NOT NULL DEFAULT '[]';

-- 系统配置表（用于持久化 OpenAI 兼容接口配置等全局设置，由管理员维护）
CREATE TABLE IF NOT EXISTS td_settings (
    key        VARCHAR(64) PRIMARY KEY,
    value      TEXT        NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 智能资料切片转换任务表（持久化队列 + 断点续跑 + 防容器重启丢失，按 user_id 严格隔离）
CREATE TABLE IF NOT EXISTS td_ingest_tasks (
    id                VARCHAR(36)      PRIMARY KEY,
    user_id           BIGINT           NOT NULL REFERENCES td_users(id) ON DELETE CASCADE,
    session_id        VARCHAR(36)      NOT NULL DEFAULT '',
    name              VARCHAR(128)     NOT NULL,
    source_type       VARCHAR(32)      NOT NULL DEFAULT 'files',
    stage             VARCHAR(32)      NOT NULL DEFAULT 'sft',
    format            VARCHAR(32)      NOT NULL DEFAULT 'messages',
    instruction       TEXT             NOT NULL DEFAULT '',
    system_prompt     TEXT             NOT NULL DEFAULT '',
    work_rel_dir      TEXT             NOT NULL DEFAULT '',
    status            VARCHAR(32)      NOT NULL DEFAULT 'queued',
    processed_chunks  INT              NOT NULL DEFAULT 0,
    total_chunks      INT              NOT NULL DEFAULT 0,
    generated_samples INT              NOT NULL DEFAULT 0,
    progress          DOUBLE PRECISION NOT NULL DEFAULT 0,
    dataset_id        VARCHAR(36)      NOT NULL DEFAULT '',
    dataset_name      VARCHAR(128)     NOT NULL DEFAULT '',
    error_message     TEXT             NOT NULL DEFAULT '',
    logs_json         TEXT             NOT NULL DEFAULT '[]',
    created_at        TIMESTAMPTZ      NOT NULL DEFAULT NOW(),
    finished_at       TIMESTAMPTZ,
    updated_at        TIMESTAMPTZ      NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_td_ingest_tasks_user_created ON td_ingest_tasks(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_td_ingest_tasks_status_created ON td_ingest_tasks(status, created_at ASC);

-- 模型融合与导出任务表（支持单/多 LoRA 合并与 HF/GGUF 导出，按 user_id 严格隔离）
CREATE TABLE IF NOT EXISTS td_model_exports (
    id                VARCHAR(36)      PRIMARY KEY,
    user_id           BIGINT           NOT NULL REFERENCES td_users(id) ON DELETE CASCADE,
    name              VARCHAR(128)     NOT NULL,
    model_name        VARCHAR(255)     NOT NULL,
    model_path        TEXT             NOT NULL,
    sources_json      TEXT             NOT NULL DEFAULT '[]',
    merge_method      VARCHAR(32)      NOT NULL DEFAULT 'linear',
    export_format     VARCHAR(32)      NOT NULL DEFAULT 'gguf',
    quantization      VARCHAR(32)      NOT NULL DEFAULT 'q4_k_m',
    keep_merged_hf    BOOLEAN          NOT NULL DEFAULT FALSE,
    status            VARCHAR(32)      NOT NULL DEFAULT 'queued',
    stage_label       VARCHAR(128)     NOT NULL DEFAULT '',
    progress          DOUBLE PRECISION NOT NULL DEFAULT 0,
    size_bytes        BIGINT           NOT NULL DEFAULT 0,
    output_rel_dir    TEXT             NOT NULL,
    log_rel_path      TEXT             NOT NULL,
    artifact_rel_path TEXT             NOT NULL DEFAULT '',
    error_message     TEXT             NOT NULL DEFAULT '',
    started_at        TIMESTAMPTZ,
    finished_at       TIMESTAMPTZ,
    created_at        TIMESTAMPTZ      NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ      NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_td_model_exports_user_created ON td_model_exports(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_td_model_exports_status ON td_model_exports(status);
