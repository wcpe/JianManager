// 使用内存文本验证许可证识别，发行矩阵由独立的工作流检查校验。
// 运行:node --test scripts/gen-licenses.test.mjs
import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  detectLicense, goLicenseRows, goLinkedModulePathsAll, manifestIsCurrent, SHIPPED_TARGETS, sourceFingerprint,
} from './gen-licenses.mjs'

const APACHE_HEAD = 'Apache License\nVersion 2.0, January 2004\nhttp://www.apache.org/licenses/'
const MIT_TEXT = 'The MIT License\n\nPermission is hereby granted, free of charge, to any person obtaining a copy'

test('单一 Apache-2.0 文本', () => {
  assert.equal(detectLicense(APACHE_HEAD + '\n TERMS AND CONDITIONS'), 'Apache-2.0')
})

test('yaml.v3 式混合文本返回 Apache-2.0 AND MIT(首命中即返回会丢尾部 MIT)', () => {
  const text = APACHE_HEAD + '\n\nThe following files were ported from libyaml\n\n' + MIT_TEXT
  assert.equal(detectLicense(text), 'Apache-2.0 AND MIT')
})

test('经典 Neither the name 第三条款 → BSD-3-Clause', () => {
  const text =
    'Redistribution and use in source and binary forms, with or without modification, are permitted ' +
    'provided that the following conditions are met:\n\n' +
    '1. Redistributions of source code must retain the above copyright notice.\n' +
    '2. Redistributions in binary form must reproduce the above copyright notice.\n' +
    '3. Neither the name of the project nor the names of its contributors may be used to endorse.'
  assert.equal(detectLicense(text), 'BSD-3-Clause')
})

test('go-difflib 式 may-not-be-used-to-endorse 第三条款 → BSD-3-Clause', () => {
  const text =
    'Redistribution and use in source and binary forms, with or without modification, are permitted ' +
    'provided that the following conditions are met:\n\n' +
    '   * Redistributions of source code must retain the above copyright notice.\n' +
    '   * Redistributions in binary form must reproduce the above copyright notice.\n' +
    '   * The name of the author may not be used to endorse or promote products derived from this software.'
  assert.equal(detectLicense(text), 'BSD-3-Clause')
})

test('仅两条款 → BSD-2-Clause', () => {
  const text =
    'Redistribution and use in source and binary forms, with or without modification, are permitted ' +
    'provided that the following conditions are met:\n\n' +
    '1. Redistributions of source code must retain the above copyright notice.\n' +
    '2. Redistributions in binary form must reproduce the above copyright notice.'
  assert.equal(detectLicense(text), 'BSD-2-Clause')
})

test('纯 MIT 文本', () => {
  assert.equal(detectLicense(MIT_TEXT), 'MIT')
})

test('不可识别文本 → Unknown', () => {
  assert.equal(detectLicense('some readme without any license text'), 'Unknown')
  assert.equal(detectLicense(''), 'Unknown')
})

test('许可证只纳入各平台交付的 Go 入口', () => {
  const full = ['./apps/control-plane', './apps/worker', './apps/jm', './apps/jmctl']
  const actual = Object.fromEntries(SHIPPED_TARGETS.map(({ goos, arch, pkgs }) => [goos + '/' + arch, pkgs]))
  assert.deepEqual(actual, {
    'linux/amd64': full,
    'windows/amd64': full,
    'linux/arm64': ['./apps/jm'],
    'darwin/amd64': ['./apps/jm'],
    'darwin/arm64': ['./apps/jm'],
  })
})

test('各目标按实际交叉编译环境取并集，不能用缺少某个平台的结果生成清单', () => {
  const seen = []
  const linked = goLinkedModulePathsAll((file, argv, { env }) => {
    assert.equal(file, 'go')
    assert.deepEqual(argv.slice(0, 3), ['list', '-deps', '-f'])
    assert.equal(env.CGO_ENABLED, '0')
    seen.push({ goos: env.GOOS, arch: env.GOARCH, pkgs: argv.slice(4) })
    return 'common\n' + env.GOOS + '/' + env.GOARCH + '\n'
  })
  assert.deepEqual(seen, SHIPPED_TARGETS)
  assert.deepEqual(linked, new Set(['common', 'linux/amd64', 'windows/amd64', 'linux/arm64', 'darwin/amd64', 'darwin/arm64']))
  assert.throws(() => goLinkedModulePathsAll(() => ''))
  assert.throws(() => goLinkedModulePathsAll((_, __, { env }) => {
    if (env.GOOS === 'darwin') throw new Error('平台不可用')
    return 'common'
  }))
})

test('许可证工具缺失、多报或漏报都不改变实际发行模块，子模块优先匹配', () => {
  const mods = ['example.org/lib', 'example.org/lib/sub', 'example.org/tests'].map((path) => ({
    path, version: 'v1.0.0', dir: path,
  }))
  const linked = new Set(['example.org/lib', 'example.org/lib/sub'])
  const readText = (dir) => {
    assert.ok(linked.has(dir))
    return MIT_TEXT
  }
  const reports = 'example.org/tests,,BSD-2-Clause\nexample.org/lib/sub/pkg,,Apache-2.0'
  for (const csv of ['', reports]) {
    const rows = goLicenseRows(mods, linked, csv, readText)
    assert.deepEqual(rows.map(({ name, license }) => [name, license]), [
      ['example.org/lib', 'MIT'],
      ['example.org/lib/sub', csv ? 'Apache-2.0' : 'MIT'],
    ])
  }
  assert.throws(() => goLicenseRows(mods.slice(0, 1), linked, '', readText))
})

test('换行和模块顺序不会影响跨平台校验，内容或链接集变化会使缓存失效', () => {
  const hash = sourceFingerprint(new Set(['a', 'b']), () => 'input\r\n')
  assert.equal(hash, sourceFingerprint(new Set(['b', 'a']), () => 'input\n'))
  assert.notEqual(hash, sourceFingerprint(new Set(['a', 'b']), () => 'changed\n'))
  assert.notEqual(hash, sourceFingerprint(new Set(['a']), () => 'input\n'))
})

test('旧指纹、重复模块、漏项和额外的测试模块均不能命中缓存', () => {
  const linked = new Set(['module'])
  const web = { scope: 'web' }
  const updater = { scope: 'client-updater' }
  const go = { scope: 'go', name: 'module' }
  const deps = [web, updater, go]
  const valid = (dependencies, sourceHash = 'current') => manifestIsCurrent({ dependencies, sourceHash }, 'current', linked)
  assert.equal(valid(deps), true)
  assert.equal(valid(deps, 'stale'), false)
  assert.equal(valid([web, go]), false)
  assert.equal(valid([web, updater]), false)
  assert.equal(valid([...deps, go]), false)
  assert.equal(valid([...deps, { scope: 'go', name: 'test-only' }]), false)
  assert.equal(valid(deps), true)
})
