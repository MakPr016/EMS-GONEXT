# Questions for the Chartered Accountant

A CA must answer these before production launch. The app's current behaviour is noted for each, so the review can confirm it or change it.

| # | Question | Current behaviour |
|---|---|---|
| 1 | **GST invoice format:** place of supply, SAC code (likely 9996xx), GSTIN rules, and whether the ticket price includes tax or tax is added on top. | Seller name, address and GSTIN come from config. `GST_PERCENT` defaults to 0, and the format is a placeholder. The ticket price is treated as **GST-inclusive**: each invoice stores `taxablePaise = round(total × 100 / (100 + GST%))` and `gstPaise = total − taxablePaise`. Invoices are created unnumbered at payment with a full snapshot (seller, buyer, event, lines, totals). |
| 2 | **Money taken and then refunded** (`paid_needs_refund`, for example a late payment when the event is full): is a tax invoice required, or only a receipt? | Issues a **receipt** (`RCPT/<FY>/<seq>`), not a tax invoice. Refunds are handled manually. Paid orders whose event is later cancelled keep their tax invoice and are flagged `needsRefund`; is a credit note required when the refund is made? |
| 3 | **Financial year of reissued invoices.** When a corrected invoice is issued after 1 April for a payment made before it, which FY does the new invoice belong to? | Uses the **FY of the reissue date** (Asia/Kolkata) and records `originalFy` and `replaces`. |
| 4 | **Complimentary tickets:** are ₹0 invoices required? | Configurable with `INVOICE_COMPLIMENTARY`, default `false` (no invoice). Free web registrations never get an invoice. |
| 5 | **Numbering:** is a gap-free sequence per FY, assigned within minutes of payment rather than at the payment instant, acceptable? | Numbers are assigned by a cron job in `paidAt` order, after a 2-minute settle window. |
