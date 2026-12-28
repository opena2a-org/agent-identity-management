// The two dates of the access review report. The server sends a date only
// when a record holds it and null otherwise, and a null is shown as the text
// below, never as a date worked out here. The last date is that of the newest
// reviewer's decision on an agent's capability in a certification campaign,
// which the label says: no review of the users in the section is recorded.

export const NO_REVIEW_RECORDED = "No review recorded";

// reviewDateText is the date as the server sent it (a UTC calendar date,
// YYYY-MM-DD), or the text for none. A missing field reads as none.
export function reviewDateText(date: string | null | undefined): string {
  return date ? date : NO_REVIEW_RECORDED;
}

export function AccessReviewDates({
  lastReviewDate,
  nextReviewDate,
}: {
  lastReviewDate: string | null | undefined;
  nextReviewDate: string | null | undefined;
}) {
  return (
    <dl className="mt-3 flex flex-wrap gap-x-8 gap-y-1 text-sm">
      <div className="flex gap-2">
        <dt className="text-ink-secondary">Last capability review</dt>
        <dd className="font-medium text-ink" data-testid="access-review-last-date">
          {reviewDateText(lastReviewDate)}
        </dd>
      </div>
      <div className="flex gap-2">
        <dt className="text-ink-secondary">Next review</dt>
        <dd className="font-medium text-ink" data-testid="access-review-next-date">
          {reviewDateText(nextReviewDate)}
        </dd>
      </div>
    </dl>
  );
}
