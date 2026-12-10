"use client";

import * as React from "react";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";

// Small form primitives for the event editor that the shared <Field> (an <input>) doesn't cover.

export function FieldShell({
  label,
  error,
  hint,
  children,
  className,
  htmlFor,
}: {
  label: string;
  error?: string;
  hint?: React.ReactNode;
  children: React.ReactNode;
  className?: string;
  htmlFor: string;
}) {
  return (
    <div className={cn("flex flex-col gap-1.5", className)}>
      <Label htmlFor={htmlFor}>{label}</Label>
      {children}
      {error ? (
        <p id={`${htmlFor}-err`} className="text-sm text-destructive">
          {error}
        </p>
      ) : hint ? (
        <p className="text-mono-label text-muted-foreground">{hint}</p>
      ) : null}
    </div>
  );
}

export function TextareaField({
  label,
  error,
  hint,
  className,
  ...props
}: React.ComponentProps<"textarea"> & { label: string; error?: string; hint?: React.ReactNode }) {
  const id = React.useId();
  return (
    <FieldShell label={label} error={error} hint={hint} className={className} htmlFor={id}>
      <Textarea id={id} aria-invalid={error ? true : undefined} aria-describedby={error ? `${id}-err` : undefined} {...props} />
    </FieldShell>
  );
}

export function SelectField({
  label,
  error,
  hint,
  className,
  children,
  ...props
}: React.ComponentProps<"select"> & { label: string; error?: string; hint?: React.ReactNode }) {
  const id = React.useId();
  return (
    <FieldShell label={label} error={error} hint={hint} className={className} htmlFor={id}>
      <select
        id={id}
        aria-invalid={error ? true : undefined}
        className="h-9 w-full rounded-3xl border border-input bg-background px-3 text-base outline-none focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/30 disabled:cursor-not-allowed disabled:opacity-50 aria-invalid:border-destructive md:text-sm"
        {...props}
      >
        {children}
      </select>
    </FieldShell>
  );
}

export function Section({ title, description, children, locked }: { title: string; description?: string; children: React.ReactNode; locked?: string }) {
  return (
    <section className="rounded-lg border border-border p-5 md:p-6">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h2 className="text-xl">{title}</h2>
        {locked ? <span className="text-mono-label text-muted-foreground">{locked}</span> : null}
      </div>
      {description ? <p className="mt-1 text-sm text-muted-foreground">{description}</p> : null}
      <div className="mt-5 grid gap-4">{children}</div>
    </section>
  );
}
