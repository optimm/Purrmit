import React, { type ReactNode, type Ref } from 'react';
import { scopeText, type Resource, type Role } from './control';

export const icons = {
  star: <path d="M12 2.5 14.6 9.4 21.5 12l-6.9 2.6-2.6 6.9-2.6-6.9L2.5 12l6.9-2.6Z"/>,
  approvals: <path d="M8 4h8l4 4v12H4V4zm0 8 2.5 2.5L16 9"/>,
  sessions: <><circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/></>,
  vault: <><rect x="4" y="10" width="16" height="11" rx="2"/><path d="M8 10V7a4 4 0 0 1 8 0v3m-4 5v2"/></>,
  profiles: <><circle cx="9" cy="8" r="3"/><path d="M3 19c.6-3 2.6-4.5 6-4.5s5.4 1.5 6 4.5M17 8h4m-2-2v4m-2 5c2.4.3 3.7 1.6 4 4"/></>,
  activity: <path d="M4 12h4l2-6 4 12 2-6h4"/>,
  repo: <><rect x="3.5" y="4" width="17" height="16" rx="3"/><path d="M8 4v16m3.5-11H16m-4.5 4H16"/></>,
  info: <><circle cx="12" cy="12" r="9"/><path d="M12 11v5m0-8h.01"/></>,
  plus: <path d="M12 5v14M5 12h14"/>,
  refresh: <path d="M20 11a8 8 0 1 0-2 6m2-11v5h-5"/>,
  close: <path d="m6 6 12 12M6 18 18 6"/>,
};
export type IconName = keyof typeof icons;
export function Icon({name}: {name: IconName}) {
  return <svg className="icon" aria-hidden="true" viewBox="0 0 24 24">{icons[name]}</svg>;
}
export function Heading({kicker, title, titleRef, children, action}: {
  kicker: string; title: string; titleRef?: Ref<HTMLHeadingElement>; children?: ReactNode; action?: ReactNode;
}) {
  return <header className="heading">
    <div><div className="kicker">{kicker}</div><h1 ref={titleRef} tabIndex={titleRef ? -1 : undefined}>{title}</h1>{children && <p className="sub">{children}</p>}</div>
    {action && <div className="heading-action">{action}</div>}
  </header>;
}
export function Card({title, aside, children}: {title: ReactNode; aside?: ReactNode; children: ReactNode}) {
  return <section className="card">
    <div className="card-head"><h2>{title}</h2>{aside}</div>
    <div className="card-body">{children}</div>
  </section>;
}
export function Badge({children, tone = 'neutral'}: {children: ReactNode; tone?: string}) {
  return <span className={`badge ${tone}`}><span className="status-dot" aria-hidden="true"/>{children}</span>;
}
export function Empty({title, children}: {title: string; children?: ReactNode}) {
  return <div className="card empty"><span className="empty-icon"><Icon name="info"/></span><h2>{title}</h2><div>{children}</div></div>;
}
export function Scope({label, title, children}: {label: string; title: ReactNode; children?: ReactNode}) {
  return <div className="scope"><div className="label">{label}</div><strong>{title}</strong>{children && <div className="scope-detail">{children}</div>}</div>;
}
export function Note({children}: {children: ReactNode}) {
  return <div className="note"><Icon name="info"/><div>{children}</div></div>;
}
export function Repo({resource, children}: {resource: Resource; children: ReactNode}) {
  return <div className="repo"><span className="repo-mark"><Icon name="repo"/></span><div><strong>{scopeText(resource)}</strong><div className="small">{children}</div></div></div>;
}
export function Roles({roles}: {roles: Role[]}) {
  return <div className="role-list">{roles.map(role => <div className="role" key={role.ID}>
    <strong>{role.ID}</strong>{role.Parent && <span className="small">Parent · {role.Parent}</span>}
    {(role.Perform ?? []).length > 0 && <div><span className="small">Performs</span><br/><code>{role.Perform?.join(', ')}</code></div>}
    {(role.Delegate ?? []).length > 0 && <div><span className="small">Delegates</span><br/><code>{role.Delegate?.join(', ')}</code></div>}
  </div>)}</div>;
}
