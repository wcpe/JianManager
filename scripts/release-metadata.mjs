// 发布元数据单一解析入口：版本真值由 Git tag 派生，不再由源码人工维护。
// 工作流只消费本脚本输出，避免 Bot 清单、二进制和 Release 名称各自推导版本。
//
// 版本形态（`git describe --tags --long --match 'v[0-9]*'` 的一条输出直接决定）：
//   - `vX.Y.Z-0-g<sha>`：当前提交正是该 tag ⇒ 裸 `X.Y.Z`（正式发布版）；
//   - `vX.Y.Z-<N>-g<sha>`（N>0）：tag 之后的开发态 ⇒ `X.Y.Z-dev+g<sha>`；
//   - 仓库尚无任何 tag：`0.0.0-dev+g<sha>`。
//
// 为什么由 git 派生而不是在源码里写版本号：源码里的版本号要靠人在每次发版后手改，
// 漏改就是漂移（本仓已发生过两次，靠补一个「重开开发窗口」提交才修回）。tag 是版本
// 唯一真源，让 tag 直接决定报告版本，就不存在「人手维护的另一份镜像」。

import { execFileSync } from 'node:child_process'
import { appendFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const SCRIPT_DIR = dirname(fileURLToPath(import.meta.url))
const REPO_ROOT = resolve(SCRIPT_DIR, '..')
const DESCRIBE_RE = /^(v\d+\.\d+\.\d+)-(\d+)-g([0-9a-f]+)$/

/**
 * 把 `git describe` 的单行输出解析成「应报告的版本」。
 * @param {string} describeOutput `git describe --tags --long --match 'v[0-9]*'` 的原样输出
 * @returns {{ version: string, isOnTag: boolean, tag: string }}
 */
export function parseGitDescribe(describeOutput) {
  const line = String(describeOutput || '').trim().split(/\r?\n/)[0] || ''
  // DESCRIBE_RE 已把 tag 段锁成 vX.Y.Z 形态，故不必再单独校验一遍 tag 格式。
  const match = line.match(DESCRIBE_RE)
  if (!match) {
    // 取不到 describe（浅克隆 / 无 tag / 非 git 仓库）时必须失败而不是编一个版本：
    // 一个能编出来的版本号会把「无法溯源」伪装成「可溯源」。
    throw new Error(`无法从 git describe 派生版本（输出：${line || '空'}）`)
  }
  const [, tag, distance, sha] = match
  const bare = tag.slice(1)
  // distance=0 表示当前提交正是该 tag 的提交：这是正式发布态的唯一定义。
  const isOnTag = distance === '0'
  return {
    tag,
    isOnTag,
    version: isOnTag ? bare : `${bare}-dev+g${sha}`,
  }
}

/** 读取当前 HEAD 的 `git describe` 输出并派生版本。 */
export function deriveVersionFromGit(opts = {}) {
  const runGit = opts.runGit || ((args) => execFileSync('git', args, {
    cwd: REPO_ROOT,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe'],
  }))
  const output = runGit(['describe', '--tags', '--long', '--match', 'v[0-9]*'])
  return parseGitDescribe(output)
}

/**
 * 正式 tag 发版门禁：tag 指向的提交必须已在 origin/master（或 master）历史上。
 * 禁止从 feature/release/* 等非主干 tip 直接打 tag 出正式版（v0.19.0 误发教训）。
 * @param {string} sha 完整或短 SHA
 * @param {{ runGit?: typeof execFileSync, masterRefs?: string[] }} [opts]
 */
export function assertFormalTagCommitOnMaster(sha, opts = {}) {
  const runGit = opts.runGit || ((args) => execFileSync('git', args, {
    cwd: REPO_ROOT,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe'],
  }))
  const masterRefs = opts.masterRefs || ['origin/master', 'master']
  if (!sha || !String(sha).trim()) {
    throw new Error('正式 tag 校验缺少提交 SHA')
  }
  let masterRef = ''
  for (const ref of masterRefs) {
    try {
      runGit(['rev-parse', '--verify', ref])
      masterRef = ref
      break
    } catch {
      // try next
    }
  }
  if (!masterRef) {
    // CI checkout 可能尚未有 origin/master：尝试 fetch
    try {
      runGit(['fetch', '--no-tags', 'origin', 'master:refs/remotes/origin/master'])
      runGit(['rev-parse', '--verify', 'origin/master'])
      masterRef = 'origin/master'
    } catch {
      throw new Error('无法解析 origin/master/master，拒绝正式 tag 发版（需能校验 tag 是否在 master 上）')
    }
  }
  try {
    // merge-base --is-ancestor A B：A 是 B 的祖先则 0
    runGit(['merge-base', '--is-ancestor', sha, masterRef])
  } catch {
    throw new Error(
      `正式 tag 对应提交 ${String(sha).slice(0, 12)} 不在 ${masterRef} 历史上；` +
        '禁止从非 master 分支打 tag 发布正式版。请先将发版提交合入 master 再打 tag。',
    )
  }
}

/**
 * 解析本次构建的发布元数据。
 *
 * @param {{ ref: string, sha: string, derive: { version: string, isOnTag: boolean, tag: string }, onMaster?: boolean }} opts
 */
export function resolveReleaseMetadata({ ref, sha, derive, onMaster = true }) {
  if (!ref || !sha) throw new Error('缺少 Git ref 或提交 SHA')
  if (!derive || !derive.version) throw new Error('缺少由 git describe 派生的版本')

  if (ref.startsWith('refs/tags/')) {
    const releaseTag = ref.slice('refs/tags/'.length)
    if (!/^v\d+\.\d+\.\d+$/.test(releaseTag)) {
      throw new Error(`正式发布 tag 格式非法：${releaseTag}`)
    }
    // tag 必须与 git describe 认到的 tag 一致：否则说明这个 tag 指的不是当前提交
    // （本地打了 tag 但 push 的是另一个提交），或仓库里有并行 tag —— 两者都不能发版。
    if (derive.tag !== releaseTag) {
      throw new Error(`tag ${releaseTag} 与 git describe 认到的 tag ${derive.tag} 不一致`)
    }
    if (!derive.isOnTag) {
      throw new Error(`tag ${releaseTag} 未指向当前提交，无法据此发布正式版`)
    }
    // 单测可传 onMaster:true 跳过；main() 默认先 assertFormalTagCommitOnMaster 再调用
    if (onMaster === false) {
      throw new Error(
        `正式 tag 对应提交 ${String(sha).slice(0, 12)} 不在 master 历史上；` +
          '禁止从非 master 分支打 tag 发布正式版。请先将发版提交合入 master 再打 tag。',
      )
    }
    return {
      version: derive.version,
      releaseTag,
      isRelease: true,
      publishRelease: true,
    }
  }

  // 非 tag ref（master 等）：
  //   - 正好位于某个正式 tag 的提交上（distance=0）⇒ 与 tag 流水线重复，不重复发布 latest；
  //   - 其余 ⇒ 开发构建，发布滚动 latest。
  if (derive.isOnTag) {
    return {
      version: derive.version,
      releaseTag: 'latest',
      isRelease: false,
      publishRelease: false,
    }
  }
  return {
    version: derive.version,
    releaseTag: 'latest',
    isRelease: false,
    publishRelease: true,
  }
}

function writeOutputs(metadata) {
  const lines = [
    `version=${metadata.version}`,
    `release_tag=${metadata.releaseTag}`,
    `is_release=${metadata.isRelease}`,
    `publish_release=${metadata.publishRelease}`,
  ]
  if (process.env.GITHUB_OUTPUT) {
    appendFileSync(process.env.GITHUB_OUTPUT, `${lines.join('\n')}\n`)
  }
  process.stdout.write(`${JSON.stringify(metadata)}\n`)
  // 位于正式 tag 提交上的非 tag ref：点明为什么跳过，便于对照双触发流水线。
  if (!metadata.isRelease && !metadata.publishRelease) {
    process.stdout.write(
      `publish_release=false：当前提交已是正式 tag 提交（版本 ${metadata.version}），` +
        '跳过 latest；正式发布由 tag push（refs/tags/vX.Y.Z）触发。\n',
    )
  }
}

function main() {
  // --print-version：只打印派生版本，供 Makefile 与本地构建复用同一实现。
  // 构建脚本与发布流水线各算一套版本，本身就是版本漂移的入口之一。
  if (process.argv.includes('--print-version')) {
    try {
      process.stdout.write(`${deriveVersionFromGit().version}\n`)
    } catch (error) {
      process.stderr.write(`${error.message}\n`)
      process.exitCode = 1
    }
    return
  }
  try {
    const ref = process.env.GITHUB_REF
    const sha = process.env.GITHUB_SHA
    // 正式 v* tag：必须先证明提交已在 master 上，再解析元数据
    if (ref && ref.startsWith('refs/tags/v') && /^refs\/tags\/v\d+\.\d+\.\d+$/.test(ref)) {
      assertFormalTagCommitOnMaster(sha)
    }
    const metadata = resolveReleaseMetadata({
      ref,
      sha,
      derive: deriveVersionFromGit(),
      onMaster: true,
    })
    writeOutputs(metadata)
  } catch (error) {
    process.stderr.write(`${error.message}\n`)
    process.exitCode = 1
  }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main()
}
