#!/bin/sh
# 从本仓库历史取出未修改的 nezha-dash v2.7.1 并构建，作为视觉对照。
set -eu
cd "$(dirname "$0")/../.."
out=tests/visual/.cache/upstream
rm -rf "$out" && mkdir -p "$out"
commit=$(git log --format=%H --grep='引入 Nezha Dash v2.7.1' -n 1)
git archive "$commit:web" | tar -x -C "$out"
cd "$out"
pnpm install --frozen-lockfile --ignore-workspace
pnpm exec vite build
