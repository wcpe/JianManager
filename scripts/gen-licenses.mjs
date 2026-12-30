//  构建期依赖与许可证扫描：覆盖 Web、Go 与客户端更新器，
// 产出 apps/control-plane-web/public/licenses.json 供前端 /licenses 页读取。**构建期生成、不手维护**。
//
// 用法：node scripts/gen-licenses.mjs            （由 Makefile `gen-licenses` 调用，build 前置）
//
// npm：license-checker-rseidelsohn（web devDependency）分别按 --production / --development 扫，
//      运行时/开发分区即据此；作者取 publisher、链接取 repository、全文读 licenseFile。
// Go：按交付平台和入口枚举依赖。go-licenses 只补充许可证类型，缺失时从模块目录识别。
// Java：调用仓库自带 Gradle wrapper 的 dependencies 标准输出，只收发行物实际 runtime/taboo 依赖；
//       任一发行来源为空时直接失败，避免生成部分清单。

import { execFileSync, execSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { existsSync, readFileSync, readdirSync, writeFileSync, mkdirSync, statSync } from 'node:fs'
import { basename, dirname, join, relative, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const SCRIPT_DIR = dirname(fileURLToPath(import.meta.url))
const REPO_ROOT = resolve(SCRIPT_DIR, '..')
//  前端迁 apps/control-plane-web（pnpm workspace，锁文件在仓库根 pnpm-lock.yaml）。
const WEB_DIR = join(REPO_ROOT, 'apps', 'control-plane-web')
const CLIENT_UPDATER_DIR = join(REPO_ROOT, 'client-updater')
const OUT_FILE = join(WEB_DIR, 'public', 'licenses.json')
const REQUIRED_SCOPES = ['web', 'go', 'client-updater']

const MAX_BUFFER = 128 * 1024 * 1024
const MAX_LICENSE_TEXT = 64 * 1024
const LICENSE_FILE_RE = /^(LICENSE|LICENCE|COPYING|NOTICE|UNLICENSE)(?:[._-][\w.-]+)?$/i
const SCRIPT_FILE = fileURLToPath(import.meta.url)
const FORCE = process.argv.includes('--force') || process.env.LICENSES_FORCE === '1'
const DEPENDENCY_INPUT_FILES = [
  join(WEB_DIR, 'package.json'),
  join(REPO_ROOT, 'pnpm-lock.yaml'),
  join(REPO_ROOT, 'go.mod'),
  join(REPO_ROOT, 'go.sum'),
  join(CLIENT_UPDATER_DIR, 'settings.gradle.kts'),
  join(CLIENT_UPDATER_DIR, 'build.gradle.kts'),
  join(CLIENT_UPDATER_DIR, 'gradle.properties'),
  join(CLIENT_UPDATER_DIR, 'gradle', 'wrapper', 'gradle-wrapper.properties'),
  join(CLIENT_UPDATER_DIR, 'wedge', 'build.gradle.kts'),
  join(CLIENT_UPDATER_DIR, 'updater-core', 'build.gradle.kts'),
]
const FINGERPRINT_FILES = [...DEPENDENCY_INPUT_FILES, SCRIPT_FILE]

/** 文件名使用仓库相对路径，文本换行统一，避免 Git 的换行设置影响跨平台校验。 */
function sourceFingerprint(linked, readInput = (file) => existsSync(file) ? readFileSync(file, 'utf8') : '') {
  const hash = createHash('sha256')
  for (const file of FINGERPRINT_FILES) {
    // 分隔符归一为 /：Windows 上 relative 产 \\,同样的输入跨平台哈希不同。
    hash.update(relative(REPO_ROOT, file).replaceAll('\\', '/'))
    hash.update('\0')
    hash.update(readInput(file).replaceAll('\r\n', '\n'))
    hash.update('\0')
  }
  // 依赖从测试移入运行时并不一定改变锁文件，实际链接的模块集合也要计入指纹。
  hash.update([...linked].sort().join('\n'))
  return hash.digest('hex')
}

/** 缓存必须同时匹配输入指纹、全部发行来源和实际链接的 Go 模块。 */
function manifestIsCurrent(manifest, sourceHash, linked) {
  if (manifest?.sourceHash !== sourceHash || !Array.isArray(manifest.dependencies)) return false
  const deps = manifest.dependencies
  if (!REQUIRED_SCOPES.every((scope) => deps.some((dep) => dep.scope === scope))) return false
  const remaining = new Set(linked)
  for (const dep of deps) {
    if (dep.scope === 'go' && !remaining.delete(dep.name)) return false
  }
  return remaining.size === 0
}

function readManifest() {
  try {
    return JSON.parse(readFileSync(OUT_FILE, 'utf8'))
  } catch {
    return null
  }
}

/** 读许可证全文（截断到上限），失败返回空串。 */
function readLicenseText(file) {
  try {
    if (!file || !existsSync(file)) return ''
    return readFileSync(file, 'utf8').slice(0, MAX_LICENSE_TEXT)
  } catch {
    return ''
  }
}

/** 仅明确的许可证文件名可作为静态公开全文，避免误收 README 等任意依赖文本。 */
function readDeclaredLicenseText(file, license) {
  const identifier = normLicense(license).replace(/[^A-Za-z0-9.+() /-]/g, '').slice(0, 160) || 'Unknown'
  const fallback = `未找到可安全公开的许可证文件；依赖声明的许可证标识：${identifier}`
  if (!file || !LICENSE_FILE_RE.test(basename(file))) return fallback
  return readLicenseText(file) || fallback
}

/** 在模块目录里找许可证文件并读取全文。 */
function readLicenseFromDir(dir) {
  try {
    const hit = readdirSync(dir).find((f) => LICENSE_FILE_RE.test(f) && statSync(join(dir, f)).isFile())
    return hit ? readLicenseText(join(dir, hit)) : ''
  } catch {
    return ''
  }
}

/** 极简 SPDX 启发式识别（仅 go-licenses 不可用时兜底用）。
 * 返回全文检出的全部许可证标识,以 ` AND ` 连接——同一文件常内嵌多份
 * 许可文本(如 yaml.v3 的 Apache-2.0 正文 + libyaml 派生 MIT 声明),
 * 首个命中即返回会静默丢掉后续许可。 */
function detectLicense(text) {
  const ids = new Set()
  if (/Apache License,?\s+Version 2\.0/i.test(text)) ids.add('Apache-2.0')
  if (/MIT License/i.test(text) || /Permission is hereby granted, free of charge/i.test(text)) ids.add('MIT')
  if (/Mozilla Public License Version 2\.0/i.test(text)) ids.add('MPL-2.0')
  if (/GNU GENERAL PUBLIC LICENSE\s+Version 3/i.test(text)) ids.add('GPL-3.0')
  else if (/GNU LESSER GENERAL PUBLIC LICENSE/i.test(text)) ids.add('LGPL')
  if (/Redistribution and use in source and binary forms/i.test(text)) {
    // BSD-3 第三条款写法不止一种:"Neither the name ..."(经典)与
    // "... may not be used to endorse or promote ..."(go-difflib)都算。
    const clause3 = /Neither the name/i.test(text)
      || /name.{0,60}may not be used to endorse/i.test(text)
    ids.add(clause3 ? 'BSD-3-Clause' : 'BSD-2-Clause')
  }
  if (/ISC License/i.test(text)) ids.add('ISC')
  return ids.size ? [...ids].join(' AND ') : 'Unknown'
}

/** licenses 字段可能是字符串或数组，归一为 ` / ` 连接的字符串。 */
function normLicense(lic) {
  if (Array.isArray(lic)) return lic.join(' / ')
  return String(lic || 'Unknown')
}

// ─────────────────────────── npm（web） ───────────────────────────

/** 跑一次 license-checker，返回 { "name@version": meta } 映射；失败抛出。 */
function runLicenseChecker(targetDir, mode /* 'production' | 'development' */) {
  const cmd = `npx --yes license-checker-rseidelsohn --json --${mode} --start "${targetDir}"`
  const out = execSync(cmd, { cwd: WEB_DIR, maxBuffer: MAX_BUFFER, stdio: ['ignore', 'pipe', 'ignore'] }).toString()
  const start = out.indexOf('{')
  const end = out.lastIndexOf('}')
  if (start < 0 || end < 0) return {}
  return JSON.parse(out.slice(start, end + 1))
}

/** 扫一个 npm 源，返回依赖数组。 */
function scanNpm(scope, dir) {
  if (!existsSync(join(dir, 'node_modules'))) {
    console.warn(`[gen-licenses] 跳过 ${scope}：未安装依赖（${join(dir, 'node_modules')} 不存在）`)
    return []
  }
  // 自身包名（排除根包，license-checker 会把被扫包自身也列出）。
  let selfName = ''
  try {
    selfName = JSON.parse(readFileSync(join(dir, 'package.json'), 'utf8')).name || ''
  } catch {
    /* ignore */
  }

  const byKey = new Map()
  for (const mode of ['production', 'development']) {
    let result
    try {
      result = runLicenseChecker(dir, mode)
    } catch (e) {
      console.warn(`[gen-licenses] ${scope} ${mode} 扫描失败：${e.message}`)
      continue
    }
    for (const [key, meta] of Object.entries(result)) {
      const at = key.lastIndexOf('@')
      const name = at > 0 ? key.slice(0, at) : key
      const version = at > 0 ? key.slice(at + 1) : ''
      if (name === selfName) continue
      // production 先入为准（同时属于 prod 的包归运行时）。
      if (byKey.has(key) && mode === 'development') continue
      byKey.set(key, {
        name,
        version,
        license: normLicense(meta.licenses),
        author: typeof meta.publisher === 'string' ? meta.publisher : '',
        url: typeof meta.repository === 'string' ? meta.repository : '',
        scope,
        ecosystem: 'npm',
        type: mode === 'production' ? 'runtime' : 'dev',
        licenseText: readDeclaredLicenseText(meta.licenseFile, meta.licenses),
      })
    }
  }
  return [...byKey.values()]
}

// ─────────────────────────────────── Go ───────────────────────────────────

/** go list -m all → [{ path, version, dir }]（跳过主模块/无版本）。 */
function goModules() {
  const out = execSync(`go list -m -f "{{.Path}}\t{{.Version}}\t{{.Dir}}\t{{.Main}}" all`, {
    cwd: REPO_ROOT,
    maxBuffer: MAX_BUFFER,
    stdio: ['ignore', 'pipe', 'ignore'],
  }).toString()
  const mods = []
  for (const line of out.split(/\r?\n/)) {
    if (!line.trim()) continue
    const [path, version, dir, main] = line.split('\t')
    if (main === 'true' || !version) continue
    mods.push({ path, version, dir })
  }
  return mods
}

// 完整发行版与仅提供命令行工具的平台使用不同的入口，避免纳入测试辅助包。
const fullPackages = ['./apps/control-plane', './apps/worker', './apps/jm', './apps/jmctl']
const SHIPPED_TARGETS = [
  { goos: 'linux', arch: 'amd64', pkgs: fullPackages },
  { goos: 'windows', arch: 'amd64', pkgs: fullPackages },
  { goos: 'linux', arch: 'arm64', pkgs: ['./apps/jm'] },
  { goos: 'darwin', arch: 'amd64', pkgs: ['./apps/jm'] },
  { goos: 'darwin', arch: 'arm64', pkgs: ['./apps/jm'] },
]

function goTargetOptions({ goos, arch }) {
  return {
    cwd: REPO_ROOT,
    maxBuffer: MAX_BUFFER,
    encoding: 'utf8',
    env: { ...process.env, GOOS: goos, GOARCH: arch, CGO_ENABLED: '0' },
    stdio: ['ignore', 'pipe', 'pipe'],
  }
}

/** 任一目标解析失败都不能用整个模块图替代，也不能把不完整的并集写入缓存。 */
function goLinkedModulePathsAll(run = execFileSync) {
  const all = new Set()
  const format = '{{if .Module}}{{if not .Module.Main}}{{.Module.Path}}{{end}}{{end}}'
  for (const target of SHIPPED_TARGETS) {
    const output = run('go', ['list', '-deps', '-f', format, ...target.pkgs], goTargetOptions(target))
    const paths = output.trim().split(/\s+/).filter(Boolean)
    if (!paths.length) throw new Error(`Go 依赖为空：${target.goos}/${target.arch}`)
    for (const path of paths) all.add(path)
  }
  return all
}

/** go-licenses 可执行路径（GOPATH/bin），不存在返回空。 */
function goLicensesBin() {
  try {
    const gobin = execSync('go env GOPATH', { stdio: ['ignore', 'pipe', 'ignore'] }).toString().trim()
    const bin = join(gobin, 'bin', process.platform === 'win32' ? 'go-licenses.exe' : 'go-licenses')
    return existsSync(bin) ? bin : ''
  } catch {
    return ''
  }
}

/** 工具可能只识别部分模块。按包路径最长前缀匹配，结果不决定模块是否入选。 */
function goLicenseRows(mods, linked, csv, readText = readLicenseFromDir) {
  const sorted = [...mods].sort((a, b) => b.path.length - a.path.length)
  const licenses = new Map()
  for (const line of csv.split(/\r?\n/)) {
    const [pkg, , license] = line.split(',')
    if (!license || license === 'Unknown') continue
    const mod = sorted.find((m) => pkg === m.path || pkg.startsWith(m.path + '/'))
    if (mod && !licenses.has(mod.path)) licenses.set(mod.path, license)
  }

  const byPath = new Map()
  for (const mod of mods) {
    if (!linked.has(mod.path)) continue
    const text = readText(mod.dir)
    byPath.set(mod.path, {
      name: mod.path,
      version: mod.version,
      license: licenses.get(mod.path) || detectLicense(text),
      author: mod.path.split('/').slice(0, 2).join('/'),
      url: `https://${mod.path}`,
      scope: 'go',
      ecosystem: 'go',
      type: 'runtime',
      licenseText: text,
    })
  }
  if (byPath.size !== linked.size) throw new Error('无法取得全部发行模块的版本信息')
  return [...byPath.values()]
}

function scanGo(linked) {
  const bin = goLicensesBin()
  const reports = []
  if (bin) {
    for (const target of SHIPPED_TARGETS) {
      try {
        reports.push(execFileSync(bin, ['csv', ...target.pkgs], goTargetOptions(target)))
      } catch {
        console.warn(`[gen-licenses] ${target.goos}/${target.arch} 未取得许可证类型，从模块目录识别`)
      }
    }
  }
  return goLicenseRows(goModules(), linked, reports.join('\n'))
}

// ─────────────────────────────── Java / Gradle ───────────────────────────────

const MAVEN_METADATA_OVERRIDES = new Map([
  [
    'com.github.luben:zstd-jni',
    { license: 'BSD-2-Clause', author: 'Luben Karavelov', url: 'https://github.com/luben/zstd-jni' },
  ],
  ['org.ow2.asm:asm', { license: 'BSD-3-Clause', author: 'OW2', url: 'https://asm.ow2.io' }],
  ['org.ow2.asm:asm-commons', { license: 'BSD-3-Clause', author: 'OW2', url: 'https://asm.ow2.io' }],
  ['org.ow2.asm:asm-tree', { license: 'BSD-3-Clause', author: 'OW2', url: 'https://asm.ow2.io' }],
])

/** 从 Gradle dependencies 文本提取去重后的 Maven 坐标。 */
function parseGradleDependencies(output) {
  const coordinates = new Map()
  for (const line of output.split(/\r?\n/)) {
    const branch = line.match(/^[\s|+\\-]*---\s+(.+)$/)
    if (!branch || branch[1].startsWith('project ')) continue
    const matched = branch[1].match(/^([^:\s]+):([^:\s]+):([^\s]+)(?:\s+->\s+([^\s]+))?/)
    if (!matched) continue
    const [, group, artifact, requestedVersion, selectedVersion] = matched
    const version = selectedVersion || requestedVersion
    if (version === 'FAILED') throw new Error(`Gradle 依赖解析失败：${group}:${artifact}`)
    coordinates.set(`${group}:${artifact}`, { group, artifact, version })
  }
  return [...coordinates.values()]
}

/** 调用项目自带 wrapper 查询指定发行 classpath；可用 LICENSES_GRADLE_OFFLINE=1 强制离线。 */
function gradleDependencies(projectDir, projectPath, configuration) {
  const wrapper = join(projectDir, process.platform === 'win32' ? 'gradlew.bat' : 'gradlew')
  if (!existsSync(wrapper)) throw new Error(`缺少 Gradle wrapper：${wrapper}`)
  const offline = process.env.LICENSES_GRADLE_OFFLINE === '1' ? '--offline ' : ''
  const command = `"${wrapper}" --console=plain --quiet ${offline}${projectPath}:dependencies --configuration ${configuration}`
  const output = execSync(command, {
    cwd: projectDir,
    maxBuffer: MAX_BUFFER,
    stdio: ['ignore', 'pipe', 'pipe'],
  }).toString()
  return parseGradleDependencies(output)
}

/** Java 元数据保持确定性；未知坐标仍入清单，但不猜测许可证与项目链接。 */
function mavenMetadata(coordinate) {
  const name = `${coordinate.group}:${coordinate.artifact}`
  return MAVEN_METADATA_OVERRIDES.get(name) || { license: 'Unknown', author: coordinate.group, url: '' }
}

/** 扫描一个 Java 发行物；空结果视为构建错误，禁止静默生成残缺清单。 */
function scanGradle(scope, projectDir, projectPath, configuration) {
  let coordinates
  try {
    coordinates = gradleDependencies(projectDir, projectPath, configuration)
  } catch (error) {
    throw new Error(`${scope} 依赖扫描失败：${error.message}`)
  }
  if (coordinates.length === 0) throw new Error(`${scope} 依赖扫描结果为空`)
  return coordinates.map((coordinate) => ({
    name: `${coordinate.group}:${coordinate.artifact}`,
    version: coordinate.version,
    ...mavenMetadata(coordinate),
    scope,
    ecosystem: 'maven',
    type: 'runtime',
    licenseText: '',
  }))
}

/** 所有发行来源必须非空，避免任何扫描失败被包装成看似成功的部分结果。 */
function assertRequiredScopes(dependencies) {
  const missing = REQUIRED_SCOPES.filter(
    (scope) => !dependencies.some((dependency) => dependency.scope === scope),
  )
  if (missing.length > 0) throw new Error(`许可证清单缺少发行来源：${missing.join(', ')}`)
}

// ─────────────────────────────────── 主流程 ───────────────────────────────────

function main() {
  const linked = goLinkedModulePathsAll()
  const sourceHash = sourceFingerprint(linked)
  const current = manifestIsCurrent(readManifest(), sourceHash, linked)
  if (process.argv.includes('--check')) {
    if (!current) throw new Error('许可证清单与发行输入不一致，请重新运行 node scripts/gen-licenses.mjs')
    console.log(`[gen-licenses] 清单有效，覆盖 ${linked.size} 个 Go 模块`)
    return
  }
  if (!FORCE && current) {
    console.log(`[gen-licenses] 依赖输入未变化，复用已有清单 → ${OUT_FILE}`)
    return
  }

  const deps = [
    ...scanNpm('web', WEB_DIR),
    ...scanGo(linked),
    ...scanGradle('client-updater', CLIENT_UPDATER_DIR, ':updater-core', 'runtimeClasspath'),
  ]
  assertRequiredScopes(deps)
  deps.sort((a, b) => a.scope.localeCompare(b.scope) || a.name.localeCompare(b.name))

  const manifest = {
    // generatedAt 由调用方/CI 注入更稳；脚本内用环境变量或留空（避免不可复现 diff 噪声）。
    generatedAt: process.env.LICENSES_GENERATED_AT || '',
    sourceHash,
    dependencies: deps,
  }

  mkdirSync(dirname(OUT_FILE), { recursive: true })
  writeFileSync(OUT_FILE, JSON.stringify(manifest, null, 2) + '\n', 'utf8')

  const runtime = deps.filter((d) => d.type === 'runtime').length
  const dev = deps.filter((d) => d.type === 'dev').length
  console.log(`[gen-licenses] 写出 ${deps.length} 条依赖（运行时 ${runtime} / 开发 ${dev}）→ ${OUT_FILE}`)
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main()
}

export { detectLicense, goLicenseRows, goLinkedModulePathsAll, manifestIsCurrent, SHIPPED_TARGETS, sourceFingerprint }
