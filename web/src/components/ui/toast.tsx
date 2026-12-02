import { Toaster as SonnerToaster, toast } from 'sonner';

export { toast };

export function Toaster({ theme }: { theme: 'light' | 'dark' }) {
  return (
    <SonnerToaster
      theme={theme}
      position="bottom-right"
      toastOptions={{
        style: {
          borderRadius: '14px',
          border: '1px solid var(--border-hairline)',
          background: 'var(--bg-elevated)',
          color: 'var(--text-primary)',
          boxShadow: 'var(--shadow-float)',
          fontSize: '13px',
        },
      }}
    />
  );
}
