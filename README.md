# TuneDeck

**TuneDeck** 是一个通用、多用户隔离的大模型微调控制台：浏览器内简洁配置参数即可一键启动 LoRA / QLoRA 微调，实时监控 GPU 显存与训练日志，无需直接操作复杂的训练 WebUI，也不对外暴露训练容器端口。

## 核心特性

- **预构建镜像一键部署**：GitHub Actions 自动构建并推送 `ayflying/tunedeck-server` 与 `ayflying/tunedeck-trainer` 到 Docker Hub，服务端无需本机编译，`docker compose up -d` 直接拉起 `PostgreSQL 16 + 控制面（GoFrame v2 + Vue 3）+ 内网 GPU 训练器`。
- **账号登录与严格用户数据隔离**：
  - 支持注册、登录、退出与环境变量预置管理员账号，密码采用 `bcrypt` 哈希，会话令牌经 SHA-256 哈希存入 PostgreSQL。
  - **数据库层隔离**：数据集（`td_datasets`）与训练任务（`td_train_jobs`）强绑定 `user_id`，接口全程校验归属权。
  - **磁盘目录隔离**：用户数据集独立存放在 `/data/users/<user_id>/`，训练日志与 LoRA 权重存放在 `/output/users/<user_id>/jobs/<job_id>/`。
  - **公共底座只读共享**：自动扫描 `/models` 目录，不绑定特定模型（支持 Qwen3、Llama3、DeepSeek、Mistral 等 HuggingFace 权重）。
- **AI 智能资料导入与 SFT/PT 双模式**：
  - 支持上传源码文件 / `.zip` 压缩包 / Markdown / TXT / CSV / JSONL，或直接粘贴 **Git 仓库链接**、**网页链接** 自动抓取并过滤依赖与二进制噪音。
  - 配置任意 OpenAI 兼容接口后，可结合用户自然语言说明自动识别推荐 `SFT（指令微调）` 或 `PT（增量预训练）`、试转 3 条样本预览并支持手动纠正后再全量后台生成。
  - 训练工作台支持 `SFT` 与 `PT` 双模式，并支持基于同底座已有成功 LoRA 任务的**两阶段接续微调（如先 PT 灌源码再 SFT 对话）**。
- **GoFrame v2 规范接口**：启动自动等待 PostgreSQL 就绪并幂等建表，自带 `/swagger` 接口文档，单端口同时托管 API 与前端页面。

## 项目知识蒸馏：把资料变成可核对的问答

1. 在「我的数据集」选取已有资料，打开「项目知识蒸馏」。可同时选纯文本和对话集；不必重新导入或删除原始数据。
2. 填写项目名与真实别名，先扫描。扫描在 TuneDeck 服务端执行，不调用大模型。名称命中、定义句式和问答数是排查信号，不代表模型学会了相应知识。缺少产品定义时，建议先补充经负责人确认的一段介绍，避免仅凭代码名猜测产品定位。
3. 确认配置的 AI 服务有权处理这些资料再生成。生成会将抽样片段和相关说明发给该服务，可能计费。建议先试 30 题；目标题数包含验收题，并非保证产量。全文统计不等于全文送入模型，概览和跨模块关系仍需核实。
4. 对照来源检查答案，剔除推测、敏感内容和重复题。单独导出验收题，检查是否与训练题只是换了说法。只将审核通过的训练问答保存为新 SFT 数据集。训练不是自动启动的。
5. 在训练工作台选择同一底座，接续已有 PT 产物做 SFT。对原底座、PT 和接续版本用相同参数逐一测试，使用新对话，不把参考答案放进系统提示词。分别记录定义、业务流程和代码问题的准确性。

## 架构概览

```text
浏览器 ──▶ http://<服务器IP>:18080
             │
             ▼
    [ tunedeck-server ]  (ayflying/tunedeck-server:latest，唯一对外端口)
        ├──▶ [ tunedeck-postgres ]  (postgres:16-alpine，仅内网，自动建表)
        └──▶ [ tunedeck-trainer ]   (ayflying/tunedeck-trainer:latest，仅内网 8090)
                  └── 调用 LLaMA-Factory 在 GPU 上执行单卡互斥微调并落盘日志与权重
```

## 目录结构

| 路径 | 说明 |
|---|---|
| `server/` | GoFrame v2 后端（`api/` 接口声明、`internal/controller/`、`internal/service/`、`internal/store/`、`internal/dbmigrate/`） |
| `web/` | Vue 3 + TypeScript + Vite 前端面板（登录页、训练工作台、实时日志监视台、数据集管理、任务与产物下载、底座模型列表） |
| `trainer/` | 内网 Python GPU 训练执行器（`worker.py`、`job_runner.py`、`gpu_probe.py`、`Dockerfile`） |
| `.github/workflows/images.yml` | GitHub Actions CI：自动测试并构建推送双镜像到 Docker Hub |
| `docker-compose.yml` | 生产一键编排（直接拉取 Docker Hub 预构建镜像） |
| `docker-compose.build.yml` | 可选本地源码构建覆盖编排 |
| `.env.example` | 环境变量与宿主机挂载路径模板 |
| `data/train.jsonl` | 内置中文问答示例数据集（新用户可在界面一键导入试跑） |

## 一键部署（推荐：使用 Docker Hub 镜像）

### 1. 准备配置与底座模型

```bash
cp .env.example .env
```

`.env` 只保留数据库与密钥/密码 5 项（镜像地址、端口与固定运行参数已直接写在 `docker-compose.yml` 中）：
- `POSTGRES_DB`、`POSTGRES_USER`、`POSTGRES_PASSWORD`
- `TUNEDECK_TRAINER_TOKEN`、`TUNEDECK_ADMIN_PASSWORD`

底座模型支持两种准备方式：
- **控制台一键拉取（推荐）**：启动后使用管理员账号进入「底座模型」页，直接选择下载源（魔搭社区 ModelScope / HF 国内镜像 / HuggingFace 官方）并输入仓库 ID（如 `Qwen/Qwen3-8B`），后台自动下载至 `./runtime/models/.downloading/`，通过 `config.json` 校验后原子入库到 `./runtime/models`；中断后重试自动断点续传。
- **手动放置 / 挂载已有目录**：将标准 HuggingFace 权重放入 `./runtime/models`（或在 `docker-compose.yml` 中改挂载服务器已有模型目录，要求包含 `config.json`）。

### 2. 拉取镜像并启动

```bash
docker compose pull
docker compose up -d
```

启动后访问：
- 控制台界面：`http://<服务器IP>:18080`
- Swagger 接口文档：`http://<服务器IP>:18080/swagger`

首次使用流程：
1. 登录预置管理员账号，或直接注册新账号（首个注册用户自动成为管理员）。
2. 进入「我的数据集」，上传自己的 `.jsonl` / `.json` 数据集，或点击「一键导入内置示例」。
3. 回到「训练工作台」，选择底座模型与数据集，点击「开始微调训练」，右侧即可实时查看进度、Loss 与训练日志。

如需本地从源码自行构建镜像，可使用覆盖编排文件：

```bash
docker compose -f docker-compose.yml -f docker-compose.build.yml up -d --build
```

## CI 自动构建与镜像发布

仓库内置 [.github/workflows/images.yml](.github/workflows/images.yml)，推送 `master` 或 `v*` 标签时自动执行：
1. Go 后端 `go vet` / `go test` / `go build`、Python 训练器单元测试、Vue 3 `vue-tsc` + `vite build` 校验；
2. 多架构构建并推送 `docker.io/<DOCKERHUB_USERNAME>/tunedeck-server`（`linux/amd64,linux/arm64`）和 `tunedeck-trainer`（`linux/amd64`），同时打上 `latest` 与 `VERSION` 版本号标签。

在 GitHub 仓库的 **Settings → Secrets and variables → Actions** 配置：
- Variable（或 Secret）：`DOCKERHUB_USERNAME`
- Secret：`DOCKERHUB_TOKEN`

## 本地开发

```bash
# 后端（GoFrame v2）
cd server
export TUNEDECK_DATABASE_LINK="pgsql:tunedeck:change_me@tcp(127.0.0.1:5432)/tunedeck?sslmode=disable"
go test ./...
go run .

# 前端（Vue 3 + Vite）
cd web
pnpm install
pnpm run dev

# 训练器单元测试
cd trainer
python3 -m unittest discover -v .
```
