import assert from 'node:assert/strict'
import test from 'node:test'

import {
  parseGitDescribe,
  deriveVersionFromGit,
  resolveReleaseMetadata,
} from './release-metadata.mjs'

test('git describe 输出解析成应报告的版本', () => {
  // 位于 tag 提交上：正式发布版，裸 X.Y.Z。
  assert.deepEqual(parseGitDescribe('v0.26.0-0-g99089de95'), {
    tag: 'v0.26.0',
    isOnTag: true,
    version: '0.26.0',
  })
  // tag 之后的开发态：带上「距离几个提交 + 精确 sha」，比固定 -dev 号信息更多。
  assert.deepEqual(parseGitDescribe('v0.26.0-1-gb0f3196fc'), {
    tag: 'v0.26.0',
    isOnTag: false,
    version: '0.26.0-dev+gb0f3196fc',
  })
  assert.deepEqual(parseGitDescribe('v0.26.0-42-gabcdef0123'), {
    tag: 'v0.26.0',
    isOnTag: false,
    version: '0.26.0-dev+gabcdef0123',
  })
})

test('git describe 无法解析时失败，不编造版本号', () => {
  // 取不到版本时必须报错：能编一个出来，就把「不可溯源」伪装成「可溯源」。
  assert.throws(() => parseGitDescribe(''), /无法从 git describe 派生版本/)
  assert.throws(() => parseGitDescribe('fatal: No names found'), /无法从 git describe 派生版本/)
  assert.throws(() => parseGitDescribe('v0.26-1-gabc'), /无法从 git describe 派生版本/)
})

test('版本 tag 不是裸 X.Y.Z 时被拒绝', () => {
  // 四段版本号与少一段的写法都不是正式版本 tag：放行会让 releaseTag 校验形同虚设。
  assert.throws(() => parseGitDescribe('v0.26.0.1-0-gabcdef0'), /无法从 git describe 派生版本/)
  assert.throws(() => parseGitDescribe('v0.26-0-gabcdef0'), /无法从 git describe 派生版本/)
})
test('正式 tag 分离 release 名称与二进制裸版本', () => {
  assert.deepEqual(
    resolveReleaseMetadata({
      ref: 'refs/tags/v0.18.0',
      sha: 'abcdef0123456789',
      derive: { tag: 'v0.18.0', isOnTag: true, version: '0.18.0' },
      onMaster: true,
    }),
    {
      version: '0.18.0',
      releaseTag: 'v0.18.0',
      isRelease: true,
      publishRelease: true,
    },
  )
})

test('tag 与 git describe 认到的 tag 不一致时拒绝发布', () => {
  assert.throws(
    () => resolveReleaseMetadata({
      ref: 'refs/tags/v0.18.0',
      sha: 'abcdef0123456789',
      derive: { tag: 'v0.17.0', isOnTag: true, version: '0.17.0' },
      onMaster: true,
    }),
    /与 git describe 认到的 tag .* 不一致/,
  )
})

test('tag 未指向当前提交时拒绝发布', () => {
  assert.throws(
    () => resolveReleaseMetadata({
      ref: 'refs/tags/v0.18.0',
      sha: 'abcdef0123456789',
      derive: { tag: 'v0.18.0', isOnTag: false, version: '0.18.0-dev+gabcdef0' },
      onMaster: true,
    }),
    /未指向当前提交/,
  )
})

test('正式 tag 不在 master 历史上时拒绝发布', () => {
  assert.throws(
    () => resolveReleaseMetadata({
      ref: 'refs/tags/v0.19.0',
      sha: 'deadbeefcafebabe',
      derive: { tag: 'v0.19.0', isOnTag: true, version: '0.19.0' },
      onMaster: false,
    }),
    /不在 master 历史上/,
  )
})

test('assertFormalTagCommitOnMaster 在 merge-base 失败时拒绝', async () => {
  const { assertFormalTagCommitOnMaster } = await import('./release-metadata.mjs')
  assert.throws(
    () => assertFormalTagCommitOnMaster('deadbeef', {
      masterRefs: ['origin/master'],
      runGit: (args) => {
        if (args[0] === 'rev-parse') return 'ok\n'
        if (args[0] === 'merge-base') {
          const err = new Error('not ancestor')
          err.status = 1
          throw err
        }
        return ''
      },
    }),
    /不在 origin\/master 历史上|禁止从非 master/,
  )
})

test('开发分支发布 latest，版本取自 git describe 派生值', () => {
  assert.deepEqual(
    resolveReleaseMetadata({
      ref: 'refs/heads/master',
      sha: 'abcdef0123456789',
      derive: { tag: 'v0.18.0', isOnTag: false, version: '0.18.0-dev+gabcdef0' },
    }),
    {
      version: '0.18.0-dev+gabcdef0',
      releaseTag: 'latest',
      isRelease: false,
      publishRelease: true,
    },
  )
})

test('普通分支位于正式 tag 提交时不重复发布 latest', () => {
  assert.deepEqual(
    resolveReleaseMetadata({
      ref: 'refs/heads/master',
      sha: 'abcdef0123456789',
      derive: { tag: 'v0.18.0', isOnTag: true, version: '0.18.0' },
    }),
    {
      version: '0.18.0',
      releaseTag: 'latest',
      isRelease: false,
      publishRelease: false,
    },
  )
})

test('deriveVersionFromGit 只消费 git describe 的输出（注入 runGit 可测）', () => {
  const derive = deriveVersionFromGit({
    runGit: (args) => {
      assert.deepEqual(args, ['describe', '--tags', '--long', '--match', 'v[0-9]*'])
      return 'v0.26.0-3-gabc1234\n'
    },
  })
  assert.deepEqual(derive, {
    tag: 'v0.26.0',
    isOnTag: false,
    version: '0.26.0-dev+gabc1234',
  })
})

test('git describe 失败时 deriveVersionFromGit 抛出而非返回假版本', () => {
  assert.throws(
    () => deriveVersionFromGit({
      runGit: () => {
        throw new Error('fatal: No names found, cannot describe anything.')
      },
    }),
    /No names found/,
  )
})
