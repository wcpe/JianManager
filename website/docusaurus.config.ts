import type {Config} from '@docusaurus/types'
import {readFileSync} from 'node:fs'
import {join} from 'node:path'
import guides from './guides.json'
import repositoryLinks from './src/remark/repository-links'

const repo = 'https://github.com/wcpe/JianManager'
const domain = readFileSync(join(__dirname, 'static/CNAME'), 'utf8').trim()
const logo = 'jianmanager-mark.svg'

const config: Config = {
  title: 'JianManager',
  tagline: '多节点游戏服务器管理面板使用手册',
  url: `https://${domain}`,
  baseUrl: '/',
  trailingSlash: false,
  organizationName: 'wcpe',
  projectName: 'JianManager',
  i18n: {defaultLocale: 'zh-Hans', locales: ['zh-Hans']},
  favicon: logo,
  staticDirectories: ['static', '../apps/control-plane-web/public/brand'],
  onBrokenLinks: 'throw',
  onBrokenAnchors: 'throw',
  markdown: {format: 'detect', hooks: {onBrokenMarkdownLinks: 'throw'}},
  clientModules: ['./src/localize-search.ts'],
  plugins: [
    [require.resolve('docusaurus-lunr-search'), {languages: ['zh'], indexBaseUrl: false, disableVersioning: true}],
  ],
  presets: [
    ['classic', {
      blog: false,
      docs: {
        path: '../docs',
        include: guides.flatMap(group => group.items.map(id => id + '.md')),
        routeBasePath: 'docs',
        sidebarPath: './sidebars.ts',
        beforeDefaultRemarkPlugins: [repositoryLinks],
        editUrl: ({docPath}: {docPath: string}) => repo + '/edit/master/docs/' + docPath,
      },
      theme: {customCss: './src/css/custom.css'},
    }],
  ],
  themeConfig: {
    navbar: {
      title: 'JianManager',
      logo: {alt: '', src: logo},
      items: [
        {type: 'docSidebar', sidebarId: 'handbook', label: '使用手册', position: 'left'},
        {label: '页面索引', to: '/docs/wiki/pages', position: 'left'},
        {label: '更新日志', href: repo + '/blob/master/CHANGELOG.md', position: 'left'},
        {label: '下载', href: repo + '/releases/latest', position: 'right'},
        {label: 'GitHub', href: repo, position: 'right'},
      ],
    },
    footer: {
      links: [
        {label: '反馈问题', href: repo + '/issues/new/choose'},
        {label: '安全报告', href: repo + '/blob/master/SECURITY.md'},
        {label: '参与贡献', href: repo + '/blob/master/CONTRIBUTING.md'},
        {label: 'MIT 许可', href: repo + '/blob/master/LICENSE'},
      ],
      copyright: 'JianManager · wcpe',
    },
    docs: {sidebar: {hideable: true}},
    prism: {additionalLanguages: ['bash', 'powershell', 'yaml', 'go']},
  },
}

export default config
