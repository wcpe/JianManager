import guides from './guides.json'

export default {
  handbook: guides.map(group => ({type: 'category', collapsed: false, ...group})),
}
