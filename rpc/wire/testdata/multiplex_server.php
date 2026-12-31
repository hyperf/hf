<?php
declare(strict_types=1);

use Hyperf\Config\Config;
use Hyperf\Context\ApplicationContext;
use Hyperf\Context\Context;
use Hyperf\Context\RequestContext;
use Hyperf\Contract\ConfigInterface;
use Hyperf\Contract\NormalizerInterface;
use Hyperf\Contract\StdoutLoggerInterface;
use Hyperf\Coordinator\Constants;
use Hyperf\Coordinator\CoordinatorManager;
use Hyperf\Di\Container;
use Hyperf\Di\Definition\DefinitionSource;
use Hyperf\Di\MethodDefinitionCollector;
use Hyperf\Di\MethodDefinitionCollectorInterface;
use Hyperf\ExceptionHandler\Formatter\DefaultFormatter;
use Hyperf\ExceptionHandler\Formatter\FormatterInterface;
use Hyperf\Framework\Logger\StdoutLogger;
use Hyperf\Rpc\Context as RpcContext;
use Hyperf\RpcMultiplex\ConfigProvider;
use Hyperf\RpcMultiplex\Constant;
use Hyperf\RpcMultiplex\Listener\RegisterProtocolListener;
use Hyperf\RpcMultiplex\TcpServer;
use Hyperf\RpcServer\Annotation\RpcService;
use Hyperf\Serializer\SimpleNormalizer;
use Hyperf\Server\CoroutineServer;
use Hyperf\Server\Event;
use Hyperf\Server\Event\MainCoroutineServerStart;
use Hyperf\Server\ServerFactory;
use Hyperf\Server\ServerInterface;
use Psr\EventDispatcher\EventDispatcherInterface;
use Swoole\Coroutine;
use Swoole\Coroutine\Channel;

define('BASE_PATH', __DIR__);
$home = getenv('HYPERF_PHP_HOME');
$loader = require "$home/root/vendor/autoload.php";
foreach (['Rpc' => 'rpc', 'RpcServer' => 'rpc-server', 'RpcMultiplex' => 'rpc-multiplex'] as $ns => $dir) {
    $loader->addPsr4("Hyperf\\$ns\\", "$home/hyperf/src/$dir/src/");
}
$loader->addPsr4('Multiplex\\', getenv('M5_MULTIPLEX_SRC') . '/');
$loader->addPsr4('Multiplex\\Socket\\', getenv('M5_MULTIPLEX_SOCKET_SRC') . '/');

final class ExampleService
{
    private Channel $gate;
    private Channel $sent;

    public function __construct(private RpcContext $context)
    {
        $this->gate = new Channel(1);
        $this->sent = new Channel(1);
    }

    public function echo(string $message): string
    {
        return $message;
    }

    public function hold(string $message): array
    {
        echo 'WAIT ', Context::get(Constant::CHANNEL_ID), PHP_EOL;
        fflush(STDOUT);
        if ($this->gate->pop(5) !== true) {
            throw new RuntimeException('release timeout');
        }
        // The deferred callback runs after TcpServer sends this response.
        Coroutine::defer(fn () => $this->sent->push(true, 1));
        $this->context->set('server', 'php');
        return [$message, RequestContext::get()->getHeaderLine('X-Trace')];
    }

    public function release(): bool
    {
        return $this->gate->push(true, 1) && $this->sent->pop(2) === true;
    }

    public function fail(): never
    {
        throw new RuntimeException('业务拒绝', 409);
    }
}

final class Lifecycle implements EventDispatcherInterface
{
    public function dispatch(object $event): object
    {
        if ($event instanceof MainCoroutineServerStart) {
            echo 'LISTEN 127.0.0.1:', $event->server->port, PHP_EOL;
            fflush(STDOUT);
        }
        return $event;
    }

    public function onClose(): void
    {
        CoordinatorManager::until(Constants::WORKER_EXIT)->resume();
    }
}

$service = ['name' => 'mux', 'settings' => Constant::DEFAULT_SETTINGS];
$container = new Container(new DefinitionSource((new ConfigProvider())()['dependencies'] + [
    NormalizerInterface::class => SimpleNormalizer::class,
    MethodDefinitionCollectorInterface::class => MethodDefinitionCollector::class,
    StdoutLoggerInterface::class => StdoutLogger::class,
    FormatterInterface::class => DefaultFormatter::class,
    EventDispatcherInterface::class => Lifecycle::class,
]));
ApplicationContext::setContainer($container);
$container->set(ConfigInterface::class, new Config(['server' => ['servers' => [$service]]]));
$container->get(RegisterProtocolListener::class)->process(new stdClass());
(new RpcService('ExampleService', 'mux', Constant::PROTOCOL_DEFAULT))->collectClass(ExampleService::class);
$factory = $container->get(ServerFactory::class);
$factory->setEventDispatcher($container->get(EventDispatcherInterface::class));
// Port zero is for the listener only. It is invalid in the PSR-7 request URI.
$factory->configure([
    'type' => CoroutineServer::class,
    'servers' => [$service + [
        'type' => ServerInterface::SERVER_BASE,
        'host' => '127.0.0.1',
        'port' => 0,
        'callbacks' => [
            Event::ON_RECEIVE => [TcpServer::class, 'onReceive'],
            Event::ON_CLOSE => [Lifecycle::class, 'onClose'],
        ],
    ]],
]);
$factory->start();
