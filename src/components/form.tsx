"use client";

import * as React from "react";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ApiError } from "@/lib/api";
import { cn } from "@/lib/utils";

type FieldProps = React.ComponentProps<typeof Input> & {
  label: string;
  name: string;
  error?: string;
  hint?: React.ReactNode;
};

export function Field({ label, name, error, hint, className, ...props }: FieldProps) {
  const id = React.useId();
  const describedBy = error ? `${id}-err` : hint ? `${id}-hint` : undefined;
  return (
    <div className={cn("flex flex-col gap-1.5", className)}>
      <Label htmlFor={id}>{label}</Label>
      <Input id={id} name={name} aria-invalid={error ? true : undefined} aria-describedby={describedBy} {...props} />
      {error ? (
        <p id={`${id}-err`} className="text-sm text-destructive">
          {error}
        </p>
      ) : hint ? (
        <p id={`${id}-hint`} className="text-mono-label text-muted-foreground">
          {hint}
        </p>
      ) : null}
    </div>
  );
}

/** Form-level message (errors or confirmations). */
export function FormMessage({ tone = "error", children }: { tone?: "error" | "info"; children: React.ReactNode }) {
  if (!children) return null;
  return (
    <p
      role={tone === "error" ? "alert" : "status"}
      className={cn(
        "rounded-md border px-3 py-2 text-sm",
        tone === "error" ? "border-destructive/30 bg-destructive/5 text-destructive" : "border-border bg-cream text-foreground",
      )}
    >
      {children}
    </p>
  );
}

/** Splits an API error into a field error (when it names a field) or a form error. */
export function useApiErrors() {
  const [fieldErrors, setFieldErrors] = React.useState<Record<string, string>>({});
  const [formError, setFormError] = React.useState<string>("");
  const reset = React.useCallback(() => {
    setFieldErrors({});
    setFormError("");
  }, []);
  const show = React.useCallback((err: unknown) => {
    if (err instanceof ApiError) {
      if (err.field) setFieldErrors({ [err.field]: err.message });
      else setFormError(err.message);
    } else {
      setFormError("Something went wrong. Check your connection and try again.");
    }
  }, []);
  return { fieldErrors, formError, reset, show };
}
