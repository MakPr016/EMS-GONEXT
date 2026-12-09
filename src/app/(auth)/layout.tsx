export default function AuthLayout({ children }: { children: React.ReactNode }) {
  return (
    <main className="flex flex-1 items-start justify-center bg-cream px-4 py-16">
      <div className="w-full max-w-md">{children}</div>
    </main>
  );
}
