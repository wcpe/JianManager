// Append-only, newest first. An action opens a page, never a state-changing API.
export const releases = [
  { version:'Unreleased',items:['admin','node','repo','audit','https','mcp','pull','history','navigation','diagnostics','messages'] },
] as const
export const actions = {
  navigation:'/users',diagnostics:'/setup?section=worker',messages:'/notifications',
  admin:'/setup?section=worker', node:'/setup?section=worker', repo:'/setup?section=git',
  audit:'/setup?section=review', https:'/setup?section=access&option=https',
  mcp:'/setup?section=access&option=mcp', pull:'/setup?section=git&option=github',
  history:'/about'
}
// Internal portable builds carry the current onboarding walkthrough.
export function releaseFor(version:string) {
  if (/^\d+\.\d+\.\d+-dev(?:\+[a-zA-Z0-9.-]+)?$/.test(version)) return releases[0]
  return releases.find(r=>r.version===version)
}
export function guidesSince(current:string,previous:string) {
  const index=releases.findIndex(v=>v===releaseFor(current))
  const end=releases.findIndex(v=>v===releaseFor(previous))
  if(index>=0&&index===end)return []
  if(index===-1)return []
  return [...new Set(releases.slice(index,end>index?end:index+1).flatMap(r=>Array.from<string>(r.items)))]
}

// Public releases after the bootstrap baseline must explicitly decide whether
// a migration walkthrough is required. Use an empty item list for notes only.
export function validateJournal(version:string, notes:Record<string,string[]>) {
  if (!/^\d+\.\d+\.\d+$/.test(version) && version!=='Unreleased') return
  const [major=0,minor=0,patch=0]=version.split('.').map(Number)
  if (major===0 && (minor<26||minor===26&&patch===0)) return
  if (!notes[version]?.length || !releases.some(row=>String(row.version)===version)) {
    throw new Error('Add version notes to CHANGELOG.md and a walkthrough decision to releaseGuides.ts')
  }
}
