# CLAUDE.md — tenkyu

全エージェント共通の行動規範は `CORE.md` にある。必ず先に読み、従うこと。

@CORE.md

# Claude Code だけへの指示

* **自動検証**: 終了時に Stop フックが `reifu hook verify` を実行し、機密スキャンの後に `task verify` を回す。手動で検証するときも `reifu hook verify` を使うこと。
