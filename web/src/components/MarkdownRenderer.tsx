import ReactMarkdown, { type Components } from 'react-markdown';
import remarkGfm from 'remark-gfm';
import { cn } from '@/lib/utils';

interface MarkdownRendererProps {
  content: string;
  className?: string;
}

const components: Components = {
  h1: ({ className, ...props }) => (
    <h1
      className={cn(
        'mt-4 mb-2 first:mt-0 text-[17px] font-semibold tracking-tight text-[var(--text-primary)]',
        className
      )}
      {...props}
    />
  ),
  h2: ({ className, ...props }) => (
    <h2
      className={cn(
        'mt-3.5 mb-1.5 first:mt-0 text-[15px] font-semibold tracking-tight text-[var(--text-primary)]',
        className
      )}
      {...props}
    />
  ),
  h3: ({ className, ...props }) => (
    <h3
      className={cn(
        'mt-3 mb-1 first:mt-0 text-[13.5px] font-semibold text-[var(--text-primary)]',
        className
      )}
      {...props}
    />
  ),
  h4: ({ className, ...props }) => (
    <h4
      className={cn(
        'mt-2.5 mb-1 first:mt-0 text-[13px] font-semibold text-[var(--text-secondary)]',
        className
      )}
      {...props}
    />
  ),
  p: ({ className, ...props }) => (
    <p
      className={cn(
        'mb-2.5 last:mb-0 text-[13px] leading-[1.6] text-[var(--text-primary)]',
        className
      )}
      {...props}
    />
  ),
  ul: ({ className, ...props }) => (
    <ul
      className={cn(
        'mb-2.5 last:mb-0 list-disc space-y-1 pl-5 text-[13px] leading-[1.6] text-[var(--text-primary)] [&.contains-task-list]:list-none [&.contains-task-list]:pl-1',
        className
      )}
      {...props}
    />
  ),
  ol: ({ className, ...props }) => (
    <ol
      className={cn(
        'mb-2.5 last:mb-0 list-decimal space-y-1 pl-5 text-[13px] leading-[1.6] text-[var(--text-primary)]',
        className
      )}
      {...props}
    />
  ),
  li: ({ className, ...props }) => (
    <li className={cn('leading-[1.55]', className)} {...props} />
  ),
  a: ({ className, onClick, ...props }) => (
    <a
      target="_blank"
      rel="noopener noreferrer"
      onClick={(e) => {
        e.stopPropagation();
        onClick?.(e);
      }}
      className={cn(
        'font-medium text-[var(--accent)] underline decoration-[var(--accent)]/40 underline-offset-2 hover:decoration-[var(--accent)]',
        className
      )}
      {...props}
    />
  ),
  blockquote: ({ className, ...props }) => (
    <blockquote
      className={cn(
        'my-2.5 border-l-2 border-[var(--border-strong)] pl-3 text-[13px] italic text-[var(--text-secondary)]',
        className
      )}
      {...props}
    />
  ),
  pre: ({ className, ...props }) => (
    <pre
      className={cn(
        'my-2.5 overflow-x-auto rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-subtle)]/75 p-3 font-mono-id text-[12px] leading-relaxed text-[var(--text-primary)] [&>code]:rounded-none [&>code]:bg-transparent [&>code]:p-0',
        className
      )}
      {...props}
    />
  ),
  code: ({ className, ...props }) => (
    <code
      className={cn(
        'rounded-md bg-[var(--bg-subtle)] px-1.5 py-0.5 font-mono-id text-[12px] text-[var(--text-primary)]',
        className
      )}
      {...props}
    />
  ),
  table: ({ className, ...props }) => (
    <div className="my-2.5 overflow-x-auto rounded-xl border border-[var(--border-hairline)]">
      <table
        className={cn(
          'w-full border-collapse text-left text-[12.5px]',
          className
        )}
        {...props}
      />
    </div>
  ),
  thead: ({ className, ...props }) => (
    <thead
      className={cn(
        'border-b border-[var(--border-hairline)] bg-[var(--bg-subtle)]/60',
        className
      )}
      {...props}
    />
  ),
  th: ({ className, ...props }) => (
    <th
      className={cn(
        'px-3 py-1.5 font-semibold text-[var(--text-secondary)]',
        className
      )}
      {...props}
    />
  ),
  td: ({ className, ...props }) => (
    <td
      className={cn(
        'border-t border-[var(--border-hairline)] px-3 py-1.5 text-[var(--text-primary)]',
        className
      )}
      {...props}
    />
  ),
  hr: ({ className, ...props }) => (
    <hr
      className={cn('my-3 border-[var(--border-hairline)]', className)}
      {...props}
    />
  ),
  input: ({ className, type, checked, ...props }) => {
    if (type === 'checkbox') {
      return (
        <input
          type="checkbox"
          readOnly
          checked={Boolean(checked)}
          className={cn(
            'pointer-events-none mr-1.5 h-3.5 w-3.5 rounded accent-[var(--accent)] align-middle',
            className
          )}
          {...props}
        />
      );
    }
    return <input type={type} className={className} {...props} />;
  },
};

export function MarkdownRenderer({
  content,
  className,
}: MarkdownRendererProps) {
  return (
    <div className={cn('break-words', className)}>
      <ReactMarkdown remarkPlugins={[remarkGfm]} components={components}>
        {content}
      </ReactMarkdown>
    </div>
  );
}
