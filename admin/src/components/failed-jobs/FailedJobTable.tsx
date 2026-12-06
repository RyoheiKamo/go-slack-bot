import { Link, useLocation } from "react-router-dom";
import type { FailedJob } from "../../types/failedJob";
import { formatDateTime } from "../../utils/date";

type Props = {
  failedJobs: FailedJob[];
};

/** App\Jobs\ProcessSlackMessageJob → ProcessSlackMessageJob */
function shortJobName(jobName: string): string {
  return jobName.split("\\").pop() || jobName;
}

export default function FailedJobTable({ failedJobs }: Props) {
  const location = useLocation();

  return (
    <table>
      <thead>
        <tr>
          <th>Failed At</th>
          <th>Job</th>
          <th>Queue</th>
          <th>Exception</th>
        </tr>
      </thead>

      <tbody>
        {failedJobs.map((failedJob) => (
          <tr key={failedJob.uuid}>
            <td>{formatDateTime(failedJob.failed_at)}</td>
            <td>
              <Link
                to={`/admin/failed-jobs/${failedJob.uuid}`}
                state={{ from: location.pathname + location.search }}
                title={failedJob.job_name}
              >
                {shortJobName(failedJob.job_name)}
              </Link>
            </td>
            <td>
              {failedJob.queue}
              <br />
              <small>{failedJob.connection}</small>
            </td>
            <td className="exception-summary">
              {failedJob.exception_summary}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
