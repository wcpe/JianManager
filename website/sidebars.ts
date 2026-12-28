import guides from './guides.json'

export default {
  handbook: guides.map(group => ({type: 'category', collapsed: group !== guides[0], ...group})),
}
