# ADR-001: Windows ネイティブウィンドウとビルド環境

Date: 2026-12-11

## Status

Accepted

## Context

個人の開発機で既存の WebView2 を使い、ポート待受とサーバー管理を避けたい。Electron 用プリセットは別ランタイムの配布を前提とし、Go CLI 用は UI のビルドを扱わない。

## Decision

minimal を維持し、Wails v3 の Go サービスと生成 TypeScript bindings を使う。互換性を最小ビルドで確認した Go・Wails を固定し、Vite の成果物を埋め込む。

## Consequences

ユーザーは単一 exe を起動できる。開発時は CLI・モジュール・フロントの版と生成順を揃える必要がある。
