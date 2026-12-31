<?php
declare(strict_types=1);

use Hyperf\AsyncQueue\Driver\RedisDriver;
use Hyperf\AsyncQueue\Job;
use Hyperf\AsyncQueue\JobMessage;

$home = getenv('HYPERF_PHP_HOME');
$loader = require "$home/root/vendor/autoload.php";
$loader->addPsr4('Hyperf\\AsyncQueue\\', "$home/hyperf/src/async-queue/src/");

// Only the retry calculator is exercised. No Redis client is substituted.
final class Timing extends RedisDriver
{
    public function __construct(array|int $delays)
    {
        $this->retrySeconds = $delays;
    }

    public function seconds(int $attempt): int
    {
        return $this->getRetrySeconds($attempt);
    }
}

$job = new class extends Job {
    public function handle(): void {}
};
$result = [];
foreach ([[0, 5], [1, 2], [4, [1, 5, 10]], [3, []]] as [$limit, $policy]) {
    $driver = new Timing($policy);
    $message = new JobMessage($job->setMaxAttempts($limit));
    $delays = [];
    while ($message->attempts()) {
        $delays[] = $driver->seconds($message->getAttempts());
    }
    $result[] = ['max' => $limit, 'executions' => $message->getAttempts(), 'delays' => $delays];
}
echo json_encode($result, JSON_THROW_ON_ERROR), PHP_EOL;
