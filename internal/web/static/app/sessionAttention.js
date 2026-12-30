export const ATTENTION_LABELS = {
  decision: 'Needs decision',
  waiting: 'Waiting for you',
  error: 'Error',
}

// The stop the server stored for the session: a local one carries it in raw,
// a remote one on itself (stop, report_target_id).
export function sessionAttention(session) {
  if (!session) return ''
  const { stop, reportTargetId, report_target_id: remoteTarget } = session.raw ?? session
  if (!reportTargetId && !remoteTarget) {
    if (stop?.reason === 'blocked') return 'decision'
    if (stop?.reason === 'asking') return 'waiting'
  }
  if (session.status === 'error') return 'error'
  return ''
}

// needsYou: the session asks you something or is blocked. An error is not an ask.
export function needsYou(session) {
  return ['decision', 'waiting'].includes(sessionAttention(session))
}

export function attentionCount(sessions, groupPath) {
  return sessions.filter(session => !session.archived && needsYou(session) &&
    (session.group === groupPath || session.group?.startsWith(groupPath + '/'))).length
}
