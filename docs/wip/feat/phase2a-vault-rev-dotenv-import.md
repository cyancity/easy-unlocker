# 第二期 A：vault rev 乐观锁 + `.env` 受控导入（交接）

分支 `feat/phase2a-vault-rev-dotenv-import`。范围只含 `broker/`、`worker/`、`internal/`、`cli/`、`docs/`；`desktop/`、`android/`、`ios/` 留给并行的第二期 B 与后续。

## 已完成

- Broker 双实现：`/v1/vault` 增加 `rev`、`expected_rev`（不等返回 409 + 当前 rev）、`since_rev`（未变返回 304）。Go 在 `broker/vault.go`，worker 在 `worker/src/vault.ts`，契约见 `docs/PROTOCOL.md`「vault 版本号」。
- `internal/dotenv`：严格只读解析 + skip/overwrite/fail 策略 + 6 类分组建议（login、totp、api、token、db、key，对齐 v2 DESIGN.md 分类）。
- `internal/vaultfile`：password.wrap 解包、vault.eu1 解密/重新加密（只换 nonce 与密文）、按条目合并且保留未知字段。
- `internal/vaultfile` 写入条目时盖单调 `updated_at`、清对应 `deleted` 墓碑、标 `origin:"dotenv"`；overwrite 只动自己导入的单栏条目。
- `easyGet import-env <file>`：`cli/cmd/easyget/importenv.go`、`importledger.go`、`cli/vaultsync.go`。

## 没做、要接着做

- Android：拉取 `GET /v1/vault?since_rev=`、按条目 id 合并、上传带 `expected_rev`。没做之前手机保存会整份覆盖电脑端导入（PARITY 已知问题 4）。
- Desktop：改用 `internal/vaultfile` 替换 `desktop/vault.go` 里的同款解密代码，再加写库上传；本 PR 不碰 `desktop/`。
- 分组建议目前只在账本里显示，没写进条目（条目没有分组字段）。
