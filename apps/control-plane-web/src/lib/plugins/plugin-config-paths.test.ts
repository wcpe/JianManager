import { describe, expect, it } from 'vitest'
import { matchPluginConfigPaths } from './plugin-config-paths'

function match(names: string[], paths: string[]) {
  return matchPluginConfigPaths(
    names.map((name) => ({ name, dir: 'plugins' })),
    paths.map((path) => ({ path })),
  )
}

describe('插件配置路径匹配', () => {
  it('只剥除明确的版本和制品后缀，保留插件、目录、文件的原始大小写', () => {
    const paths = ['plugins/My-Plugin/config.YML', 'plugins/Geo2/geo.json', 'plugins/Foo-Bar/advanced/settings.toml']
    const names = ['My-Plugin-v2.0.1.jar.disabled', 'Geo2.jar', 'Foo-Bar_1.2-SNAPSHOT.jar']
    expect(match(names, paths)).toEqual(new Map(names.map((name, i) => [name, paths[i]] as const)))
  })

  it('目录内有多个文件时只选唯一的顶层主配置，不按出现顺序猜测', () => {
    const path = 'plugins/Foo/config.yml'
    expect(match(['Foo.jar'], ['plugins/Foo/bar/config.yml', path, 'plugins/Foo/lang.yml']).get('Foo.jar')).toBe(path)
    expect(match(['Foo.jar'], [path, 'plugins/Foo/config.json'])).toEqual(new Map())
    expect(match(['Foo.jar'], ['plugins/Foo/en.yml', 'plugins/Foo/fr.yml'])).toEqual(new Map())
  })

  it('不匹配前缀、大小写不同、非插件目录、无效路径或非配置文件', () => {
    expect(match(['Foo.jar', 'Foo-2.jar', 'Foo-1.2-custom.jar'], [
      'plugins/FooBar/config.yml', 'plugins/foo/config.yml', 'mods/Foo/config.yml', 'config.yml',
      'plugins/Foo/../Bar/config.yml', '/plugins/Foo/config.yml', 'plugins/Foo/readme.txt',
    ])).toEqual(new Map())
    expect(match(['Foo-2.jar', 'Foo-1.2-custom.jar'], ['plugins/Foo/config.yml'])).toEqual(new Map())
  })

  it('多个制品指向同一目录或同一制品可指向多个目录都视为歧义', () => {
    const paths = ['plugins/Foo/config.yml']
    expect(match(['Foo.jar', 'Foo-1.2.jar'], paths)).toEqual(new Map())
    expect(match(['Foo.jar', 'Foo.jar'], paths)).toEqual(new Map())
    expect(match(['Foo-1.2.jar'], [...paths, 'plugins/Foo-1.2/config.yml'])).toEqual(new Map())
  })

  it('同名模组不参与插件匹配', () => {
    const files = [{ path: 'plugins/Foo/config.yml' }]
    const mod = { name: 'Foo.jar', dir: 'mods' }
    expect(matchPluginConfigPaths([mod], files)).toEqual(new Map())
    expect(matchPluginConfigPaths([mod, { ...mod, dir: 'plugins' }], files).get(mod.name)).toBe(files[0].path)
  })
})
