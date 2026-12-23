// ── i18n — Bilingual Support (EN/ES) ──────────────────

const translations = {
  en: {
    // Nav
    overview: 'Overview',
    projects: 'Projects',
    databases: 'Databases',
    logs: 'Logs',

    // Overview
    containersRunning: 'Containers Running',
    runtimeHealth: 'Runtime health',
    containerMemory: 'container memory',
    bounded: 'bounded',
    warnings: 'warnings',
    unbounded: 'unbounded',
    noRuntimeSamples: 'No active container samples yet',
    controlPlane: 'control plane',
    hostService: 'host dnsmasq',
    dnsMissingHint: 'run: damp setup-dns',
    serviceActionComplete: 'Service state updated',
    startMinimal: 'Start core',
    stopEngine: 'Stop services',
    minimalStarted: 'Core services started',
    engineStopped: 'Core services stopped (dashboard kept alive)',
    dampEngine: 'DAMP Engine',
    start: 'Start',
    stop: 'Stop',
    restart: 'Restart',
    open: 'Open',
    starting: 'Starting...',
    stopping: 'Stopping...',
    quickAccess: 'Quick Access',
    services: 'Services',
    reverseProxy: 'Reverse Proxy & SSL',
    emailTesting: 'Email Testing',
    dbManagement: 'DB Management',
    cache: 'In-Memory Cache',
    dns: 'Wildcard DNS',

    // Projects
    newProject: 'Create New Project',
    newProjectHint: 'Scaffolds a ready-to-run project with Dampfile, HTTPS domain, and resource limits.',
    optionalFolder: 'Target folder (optional — defaults to ~/damp-projects/<name>)',
    adoptProject: 'Adopt Existing Project Folder',
    adoptHint: 'Auto-detects Laravel, CI4, Symfony, WordPress, legacy PHP (5.6/7.4), or Node/Vite without overwriting existing Dockerfiles.',
    projectPath: 'Project path',
    adding: 'Configuring & starting...',
    failedAdopt: 'Failed to adopt project',
    create: 'Create & Start',
    adoptBtn: 'Adopt & Start',
    creating: 'Creating...',
    refresh: 'Refresh',
    noProjects: 'No projects registered yet',
    noProjectsHint: 'Adopt an existing folder or create a new project in the Projects tab',
    templates: 'Available Runtimes',
    creatingDbCaddy: 'Scaffolding project, configuring Caddy SSL, and starting containers...',
    failedCreate: 'Failed to create project',
    repair: 'Repair',
    relinkFolder: 'Relink Folder',
    missingCompose: 'Missing docker-compose.yml',
    folderNotFound: 'Folder not found',
    unlinked: 'Unlinked folder',
    fixProject: 'Link folder to repair',
    createDbLabel: 'Create MySQL database',
    preservedCompose: 'Existing docker-compose.yml detected (will be preserved)',
    viewLogs: 'View container logs',

    // Databases
    mysqlDatabases: 'MySQL Databases',
    postgresDatabases: 'PostgreSQL Databases',
    createDatabase: 'Create Database',
    noDatabases: 'No user databases yet',
    connected: 'Connected',
    offline: 'Offline',
    startPostgres: 'Start PostgreSQL',
    startRedis: 'Start Redis',
    startMysql: 'Start MySQL',
    serviceOfflineDb: 'Service is stopped. Start it to view or create databases.',
    dbCreated: 'Database created',
    dbDropped: 'Database dropped',
    exportSql: 'Export .sql dump',

    // Logs
    selectContainer: 'Select container...',
    clear: 'Clear',
    autoScroll: 'Auto-scroll',
    selectContainerHint: 'Select a container above to stream live or recent logs...',
    connecting: 'Connecting to logs for',
    connectionLost: 'Stream disconnected. Reconnecting...',

    // Shared
    containers: 'containers',
    cannotConnect: 'Cannot connect to DAMP API',
    cannotLoad: 'Cannot load data',
    error: 'Error',
    active: 'Active',
    stopped: 'Stopped',
    exited: 'Stopped',
    created: 'Pending',
    running: 'Running',
    no_containers: 'No managed containers found',
    cancel: 'Cancel',
    browse: 'Browse',
    select_folder: 'Select Project Folder',
    select_this_folder: 'Use this folder',
    please_select_folder: 'Please select an existing project folder first',
    empty_directory: 'No subdirectories',
    project_preview: 'Detected Stack Preview',
    domain: 'Domain',
    database: 'Database',
  },
  es: {
    // Nav
    overview: 'General',
    projects: 'Proyectos',
    databases: 'Bases de datos',
    logs: 'Logs',

    // Overview
    containersRunning: 'Contenedores Activos',
    runtimeHealth: 'Salud y presupuesto de RAM',
    containerMemory: 'RAM en contenedores',
    bounded: 'con límite',
    warnings: 'alertas',
    unbounded: 'sin límite',
    noRuntimeSamples: 'Sin muestras activas todavía',
    controlPlane: 'plano de control',
    hostService: 'dnsmasq en host',
    dnsMissingHint: 'ejecuta: damp setup-dns',
    serviceActionComplete: 'Estado del servicio actualizado',
    startMinimal: 'Iniciar núcleo',
    stopEngine: 'Detener servicios',
    minimalStarted: 'Servicios base iniciados',
    engineStopped: 'Servicios detenidos (el dashboard sigue activo)',
    dampEngine: 'Motor DAMP',
    start: 'Iniciar',
    stop: 'Detener',
    restart: 'Reiniciar',
    open: 'Abrir',
    starting: 'Iniciando...',
    stopping: 'Deteniendo...',
    quickAccess: 'Acceso Rápido',
    services: 'Servicios',
    reverseProxy: 'Proxy Inverso y SSL',
    emailTesting: 'Correo de Prueba',
    dbManagement: 'Gestión de BD',
    cache: 'Caché en Memoria',
    dns: 'DNS Comodín',

    // Projects
    newProject: 'Crear Proyecto Nuevo',
    newProjectHint: 'Genera un proyecto listo para correr con Dampfile, dominio HTTPS y límites de RAM.',
    optionalFolder: 'Carpeta destino (opcional — por defecto ~/damp-projects/<nombre>)',
    adoptProject: 'Adoptar Carpeta de Proyecto Existente',
    adoptHint: 'Autodetecta Laravel, CI4, Symfony, WordPress, PHP legacy (5.6/7.4) o Node/Vite sin pisar tus Dockerfiles existentes.',
    projectPath: 'Ruta del proyecto',
    adding: 'Configurando e iniciando...',
    failedAdopt: 'No se pudo adoptar el proyecto',
    create: 'Crear e Iniciar',
    adoptBtn: 'Adoptar e Iniciar',
    creating: 'Creando...',
    refresh: 'Actualizar',
    noProjects: 'Aún no hay proyectos registrados',
    noProjectsHint: 'Adopta una carpeta existente o crea un proyecto en la pestaña Proyectos',
    templates: 'Runtimes Disponibles',
    creatingDbCaddy: 'Generando archivos, configurando SSL en Caddy e iniciando contenedores...',
    failedCreate: 'Error al crear el proyecto',
    repair: 'Reparar',
    relinkFolder: 'Vincular Carpeta',
    missingCompose: 'Falta docker-compose.yml',
    folderNotFound: 'Carpeta no encontrada',
    unlinked: 'Carpeta sin vincular',
    fixProject: 'Vincular carpeta para reparar',
    createDbLabel: 'Crear base de datos MySQL',
    preservedCompose: 'docker-compose.yml existente detectado (se conservará intacto)',
    viewLogs: 'Ver logs del contenedor',

    // Databases
    mysqlDatabases: 'Bases MySQL',
    postgresDatabases: 'Bases PostgreSQL',
    createDatabase: 'Crear Base de Datos',
    noDatabases: 'Sin bases de datos de usuario',
    connected: 'Conectado',
    offline: 'Apagado',
    startPostgres: 'Iniciar PostgreSQL',
    startRedis: 'Iniciar Redis',
    startMysql: 'Iniciar MySQL',
    serviceOfflineDb: 'El servicio está detenido. Inícialo para ver o crear bases de datos.',
    dbCreated: 'Base de datos creada',
    dbDropped: 'Base de datos eliminada',
    exportSql: 'Exportar respaldo .sql',

    // Logs
    selectContainer: 'Seleccionar contenedor...',
    clear: 'Limpiar',
    autoScroll: 'Auto-scroll',
    selectContainerHint: 'Selecciona un contenedor arriba para ver sus logs en vivo...',
    connecting: 'Conectando a los logs de',
    connectionLost: 'Stream desconectado. Reconectando...',

    // Shared
    containers: 'contenedores',
    cannotConnect: 'No se puede conectar a la API de DAMP',
    cannotLoad: 'No se pudieron cargar los datos',
    error: 'Error',
    active: 'Activo',
    stopped: 'Detenido',
    exited: 'Detenido',
    created: 'Pendiente',
    running: 'Activo',
    no_containers: 'No se encontraron contenedores gestionados',
    cancel: 'Cancelar',
    browse: 'Explorar',
    select_folder: 'Seleccionar Carpeta del Proyecto',
    select_this_folder: 'Usar esta carpeta',
    please_select_folder: 'Selecciona primero la carpeta del proyecto',
    empty_directory: 'Sin subcarpetas',
    project_preview: 'Vista Previa del Stack Detectado',
    domain: 'Dominio',
    database: 'Base de datos',
  }
};

let currentLang = localStorage.getItem('damp-lang') || 'en';

function t(key) {
  return (translations[currentLang] && translations[currentLang][key]) || translations.en[key] || key;
}

function escapeHtml(str) {
  if (str === null || str === undefined) return '';
  return String(str)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function setLang(lang) {
  currentLang = lang;
  localStorage.setItem('damp-lang', lang);
  document.documentElement.lang = lang;

  var navOverview = document.querySelector('[data-view="overview"]');
  var navProjects = document.querySelector('[data-view="projects"]');
  var navDatabases = document.querySelector('[data-view="databases"]');
  var navLogs = document.querySelector('[data-view="logs"]');
  if (navOverview) navOverview.innerHTML = '<span class="nav-icon" aria-hidden="true">&#9673;</span> <span>' + t('overview') + '</span>';
  if (navProjects) navProjects.innerHTML = '<span class="nav-icon" aria-hidden="true">&#9881;</span> <span>' + t('projects') + '</span>';
  if (navDatabases) navDatabases.innerHTML = '<span class="nav-icon" aria-hidden="true">&#9776;</span> <span>' + t('databases') + '</span>';
  if (navLogs) navLogs.innerHTML = '<span class="nav-icon" aria-hidden="true">&#9783;</span> <span>' + t('logs') + '</span>';

  document.querySelectorAll('.lang-btn').forEach(function(btn) {
    var active = btn.dataset.lang === lang;
    btn.classList.toggle('active', active);
    btn.setAttribute('aria-pressed', active);
  });

  var rawHash = location.hash.slice(1) || '/';
  navigate(rawHash);
}
