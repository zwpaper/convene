import * as React from 'react';
import { cva, type VariantProps } from 'class-variance-authority';
import { cn } from '@/lib/utils';

const badgeVariants = cva(
  'inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium leading-tight tracking-tight select-none',
  {
    variants: {
      variant: {
        default: 'bg-[var(--bg-subtle)] text-[var(--text-secondary)]',
        accent: 'bg-[var(--accent-soft)] text-[var(--accent)]',
        danger: 'bg-[var(--danger-soft)] text-[var(--danger)]',
        warning: 'bg-[var(--warning-soft)] text-[var(--warning)]',
        success: 'bg-[var(--success-soft)] text-[var(--success)]',
        outline:
          'border border-[var(--border-strong)] text-[var(--text-secondary)]',
      },
    },
    defaultVariants: {
      variant: 'default',
    },
  }
);

export interface BadgeProps
  extends React.HTMLAttributes<HTMLSpanElement>,
    VariantProps<typeof badgeVariants> {}

export function Badge({ className, variant, ...props }: BadgeProps) {
  return (
    <span className={cn(badgeVariants({ variant }), className)} {...props} />
  );
}
