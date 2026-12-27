import { ChevronRight } from 'lucide-react';
import type React from 'react';
import { Link } from 'react-router';
import { cn } from '../../utils';

/** Small pieces shared by the project data and panel dialogs. */

const CONVERSATION_ACTOR = 'conversation:';

interface ActorProps {
  by: string;
  /** Begins a sentence. */
  first?: boolean;
  onOpen?: () => void;
}

/** Who made a change: a user by name, or an agent with a link to its chat. */
export const Actor = ({ by, first, onOpen }: ActorProps) => {
  const article = first ? 'A' : 'a';
  if (by.startsWith(CONVERSATION_ACTOR)) {
    return (
      <Link
        className="underline underline-offset-2"
        onClick={onOpen}
        to={`/c/${encodeURIComponent(by.slice(CONVERSATION_ACTOR.length))}`}
      >
        {article}n agent
      </Link>
    );
  }
  return by.replace(/^user:?/, '') || `${article} user`;
};

interface SectionProps {
  title: string;
  className?: string;
  children: React.ReactNode;
}

export const Section = ({ title, className = 'mt-4 gap-2', children }: SectionProps) => (
  <section aria-label={title} className={cn('flex flex-col', className)}>
    <h3 className="m-0 font-mono text-[0.82rem] font-semibold">{title}</h3>
    {children}
  </section>
);

/** Text with what can be done about it at the end of the line. */
export const Row = ({ children }: { children: React.ReactNode }) => (
  <div className="flex items-center justify-between gap-3 text-[0.76rem]">{children}</div>
);

export const Muted = ({
  children,
  className,
}: {
  children: React.ReactNode;
  className?: string;
}) => (
  <span className={cn('text-[0.72rem] leading-5 text-[var(--kodelet-muted)]', className)}>
    {children}
  </span>
);

interface SmallButtonProps extends Omit<React.ButtonHTMLAttributes<HTMLButtonElement>, 'type'> {
  primary?: boolean;
  /** Deletes something. */
  danger?: boolean;
}

export const SmallButton = ({ primary, danger, ...props }: SmallButtonProps) => (
  <button
    {...props}
    className={cn(
      primary ? 'new-chat-primary-button' : 'new-chat-secondary-button',
      danger && 'is-danger',
      'shrink-0'
    )}
    style={{ minHeight: '1.8rem', padding: '0 0.65rem', fontSize: '0.7rem' }}
    type="button"
  />
);

interface DisclosureProps {
  title: string;
  note?: React.ReactNode;
  open: boolean;
  onToggle: () => void;
  children: React.ReactNode;
}

export const Disclosure = ({ title, note, open, onToggle, children }: DisclosureProps) => (
  <li className="list-none border-t border-[var(--sidebar-stroke-strong)] font-mono first:border-t-0">
    <button
      aria-expanded={open}
      className="flex min-h-10 w-full cursor-pointer items-center gap-2 border-0 bg-transparent p-0 text-left text-[0.78rem]"
      onClick={onToggle}
      type="button"
    >
      <ChevronRight
        aria-hidden="true"
        className={cn('h-3.5 w-3.5 shrink-0 transition-transform', open && 'rotate-90')}
      />
      <span className="min-w-0 flex-1 truncate">{title}</span>
      <Muted className="shrink-0">{note}</Muted>
    </button>
    {open ? <div className="flex flex-col gap-2 pb-3 pl-[1.375rem]">{children}</div> : null}
  </li>
);
