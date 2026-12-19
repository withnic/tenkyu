# GEMINI.md — tenkyu

全エージェント共通の行動規範は `CORE.md` にある。作業を始める前に必ず `CORE.md` を読み、従うこと。本ファイルには Gemini CLI だけへの指示を書く。

@CORE.md

# Gemini CLI だけへの指示

* **自動検証**: 終了時に AfterAgent フックが `reifu hook verify` を実行し、機密スキャンの後に `task verify` を回す。手動で検証するときも `reifu hook verify` を使うこと。
