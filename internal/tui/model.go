package tui

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/observation"
)

type appModel struct {
	podDashboard          podDashboardState
	tracePanel            tracePanel
	sessionPanel          sessionPanel
	historyPanel          historyPanel
	replicaPanel          replicaPanel
	ctx                   context.Context
	client                client.SnapshotReader
	observationReader     observation.Reader
	connectionDescription string
	opts                  Options
	view                  viewMode
	sort                  sortMode
	query                 string
	searching             bool
	help                  bool
	paused                bool
	focus                 focusMode
	width                 int
	height                int
	viewports             [viewModeCount]viewport
	action                actionState
	actionExecutor        actionExecutor

	currentNamespace    string
	currentNode         string
	currentWorkloadKind string
	currentWorkloadName string
	selectedPodNS       string
	selectedPodName     string
	detail              entityRef
	detailParent        viewMode
	detailSection       detailSection

	data             snapshotData
	podList          *podListCache
	podTrends        map[string]int8
	lastRefresh      time.Time
	statusErr        error
	loading          bool
	fetchGeneration  uint64
	containerLoading bool
	containerErr     error
	selectedHistory  selectedHistory
	historyCancel    context.CancelFunc
	selectedNode     selectedNode
	nodeCancel       context.CancelFunc
	selectedVolumes  selectedVolumes
	volumeCancel     context.CancelFunc
}

type fetchMsg struct {
	generation uint64
	data       snapshotData
	err        error
}

type completeFetchMsg struct {
	generation uint64
	data       client.CurrentSnapshot
	err        error
}

type tickMsg time.Time

type historyMsg struct {
	namespace  string
	podName    string
	generation uint64
	series     []api.PodHistory
	err        error
}

func newModel(ctx context.Context, opts Options, reader client.SnapshotReader, description string) appModel {
	m := appModel{
		ctx:                   ctx,
		client:                reader,
		connectionDescription: description,
		opts:                  opts,
		view:                  viewPods,
		sort:                  sortRisk,
		loading:               true,
		fetchGeneration:       1,
		podTrends:             make(map[string]int8),
		podList:               &podListCache{},
		actionExecutor:        localActionExecutor{},
	}
	m.resizeViewports()
	return m
}

func (m appModel) Init() tea.Cmd {
	return tea.Batch(m.fetchCmd(), m.tickCmd(), m.discoverTraceCmd())
}

func (m appModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case traceDiscoveryMsg:
		m.tracePanel.client, m.tracePanel.available = msg.client, msg.err == nil && msg.client != nil
		return m, nil
	case tracePreparedMsg:
		command := m.receiveTracePrepared(msg)
		return m, command
	case traceUpdateMsg:
		command := m.receiveTraceUpdate(msg)
		return m, command
	case traceExportMsg:
		if msg.generation == m.tracePanel.generation {
			m.tracePanel.err = msg.err
			m.tracePanel.exportMode = "saved"
			if msg.err != nil {
				m.tracePanel.exportMode = "path"
			}
		}
		return m, nil
	case discoveryMsg:
		return m.receiveDiscovery(msg)
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.resizeViewports()
		if !m.layout().splitDetail {
			m.focus = focusTable
		}
		m.reconcileCurrentViewport("")
		return m, m.ensureHistoryTarget()
	case tickMsg:
		m.expireSession(time.Now().UTC())
		m.expireVolumes(time.Now().UTC())
		if m.paused {
			return m, m.tickCmd()
		}
		return m, tea.Batch(m.beginFetch(), m.historyRefreshCmd(), m.nodeRefreshCmd(), m.volumeRefreshCmd(), m.tickCmd())
	case fetchMsg:
		if msg.generation != 0 && msg.generation != m.fetchGeneration {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			if client.IsForbidden(msg.err) {
				m.fetchGeneration++
				m.clearRevokedData()
			}
			m.statusErr = msg.err
			return m, nil
		}
		summaryOnly := !msg.data.ContainersLoaded
		if summaryOnly && m.data.ContainersLoaded {
			m.statusErr = nil
			return m, m.beginCompleteFetch()
		}
		selectedKey := m.selectedEntityKey()
		if !m.restricted() {
			m.updatePodTrends(msg.data.Pods)
		}
		m.data = msg.data
		m.lastRefresh = time.Now()
		m.statusErr = nil
		m.reconcileCurrentViewport(selectedKey)
		commands := []tea.Cmd{m.ensureHistoryTarget()}
		if summaryOnly {
			commands = append(commands, m.beginCompleteFetch())
		}
		return m, tea.Batch(commands...)
	case completeFetchMsg:
		if msg.generation != m.fetchGeneration {
			return m, nil
		}
		m.containerLoading = false
		if msg.err != nil {
			if client.IsForbidden(msg.err) {
				m.fetchGeneration++
				m.clearRevokedData()
				m.statusErr = msg.err
				return m, nil
			}
			m.containerErr = msg.err
			if m.requiresContainers() {
				m.statusErr = msg.err
			}
			return m, nil
		}
		selectedKey := m.selectedEntityKey()
		m.updatePodTrends(msg.data.Pods)
		m.data.Namespaces = msg.data.Namespaces
		m.data.Workloads = msg.data.Workloads
		m.data.Pods = msg.data.Pods
		m.data.Containers = msg.data.Containers
		m.data.ContainersLoaded = true
		m.containerErr = nil
		m.data.FetchedAt = time.Now().UTC()
		m.lastRefresh = time.Now()
		m.statusErr = nil
		m.reconcileCurrentViewport(selectedKey)
		return m, m.ensureHistoryTarget()
	case replicaPanelMsg:
		m.receiveReplicaPanel(msg)
		return m, nil
	case historyPanelMsg:
		m.receiveHistoryPanel(msg)
		return m, nil
	case historyMsg:
		if m.selectedHistory.complete(msg, time.Now()) {
			m.cancelHistoryRequest()
			m.syncDetailViewport()
		}
		return m, nil
	case nodeMsg:
		command := m.receiveNode(msg)
		return m, command
	case volumeMsg:
		m.receiveVolumes(msg)
		return m, nil
	case sessionPanelMsg:
		m.receiveSessionPanel(msg)
		return m, nil
	case actionMsg:
		m.completeAction(msg)
		return m, nil
	case tea.PasteMsg:
		if m.sessionPanel.open && !m.sessionPanel.loading && m.sessionPanel.mode != sessionMenu {
			m.appendSessionInput(msg.Content)
		}
		return m, nil
	case tea.KeyPressMsg:
		return m.handleKey(msg)
	default:
		return m, nil
	}
}

func (m *appModel) clearRevokedData() {
	m.revokeTraceEvidence()
	m.clearSessionPanel()
	m.closeReplicaPanel()
	m.closeHistoryPanel()
	m.clearVolumeTarget()
	m.clearNodeTarget()
	m.clearHistoryTarget()
	m.data = snapshotData{}
	m.podTrends = make(map[string]int8)
	m.lastRefresh = time.Time{}
	m.invalidateActions()
	m.currentNamespace = ""
	m.currentNode = ""
	m.currentWorkloadKind = ""
	m.currentWorkloadName = ""
	m.selectedPodNS = ""
	m.selectedPodName = ""
	m.detail = entityRef{}
	m.podDashboard = podDashboardState{}
	m.containerLoading = false
	m.containerErr = nil
}

func (m *appModel) updatePodTrends(next []api.PodSnapshot) {
	previous := make(map[string]uint64, len(m.data.Pods))
	for _, pod := range m.data.Pods {
		previous[podKey(pod.Namespace, pod.PodName)] = pod.Memory.TotalBytes
	}
	trends := make(map[string]int8, len(next))
	for _, pod := range next {
		key := podKey(pod.Namespace, pod.PodName)
		before, ok := previous[key]
		// A Pod with nothing measured, now or before, has no figure to compare.
		if !api.PodIsMeasured(pod) {
			delete(previous, key)
			ok = false
		}
		if !ok || pod.Memory.TotalBytes == before {
			trends[key] = 0
		} else if pod.Memory.TotalBytes > before {
			trends[key] = 1
		} else {
			trends[key] = -1
		}
	}
	m.podTrends = trends
}

func (m appModel) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	// Before mode dispatch: Ctrl+C carries no text, so the text inputs would drop it.
	if msg.String() == "ctrl+c" {
		return m.quit()
	}
	if m.tracePanel.open {
		return m.tracePanelKey(msg)
	}
	if m.sessionPanel.open {
		return m.sessionPanelKey(msg)
	}
	if m.replicaPanel.open {
		return m.replicaPanelKey(msg)
	}
	if m.historyPanel.open {
		return m.historyPanelKey(msg)
	}
	if m.action.mode != actionClosed {
		return m.handleActionKey(msg)
	}
	if m.searching {
		switch msg.String() {
		case "esc":
			m.searching = false
			m.query = ""
			m.resetCurrentViewport()
		case "enter":
			m.searching = false
		case "backspace":
			if len(m.query) > 0 {
				runes := []rune(m.query)
				m.query = string(runes[:len(runes)-1])
				m.resetCurrentViewport()
			}
		default:
			if msg.Key().Text != "" {
				m.query += msg.Key().Text
				m.resetCurrentViewport()
			}
		}
		return m, m.ensureHistoryTarget()
	}

	if m.isPodDashboard() && m.help && msg.String() == "esc" {
		m.help = false
		return m, nil
	}
	if m.isPodDashboard() && !m.help {
		if handled, command := m.podDashboardKey(msg.String()); handled {
			return m, command
		}
	}
	switch msg.String() {
	case "T":
		m.openTracePanel()
		return m, nil
	case "q":
		return m.quit()
	case "?":
		m.help = !m.help
	case "I":
		command := m.openSessionPanel()
		return m, command
	case "B":
		command := m.openReplicaPanel()
		return m, command
	case "H":
		command := m.openHistoryPanel()
		return m, command
	case "a":
		m.action.mode = actionMenu
		m.action.err = nil
	case "R":
		return m, m.startRecommendation()
	case "x":
		return m, m.startCompare()
	case "C":
		m.beginCapture()
	case "y":
		return m.copyCurrentCommand()
	case "r":
		return m, tea.Batch(m.beginFetch(), m.historyRefreshCmd(), m.nodeRefreshCmd(), m.volumeRefreshCmd())
	case "/":
		m.searching = true
	case "space":
		m.paused = !m.paused
		if m.paused {
			m.cancelNodeRequest()
			m.cancelVolumeRequest()
		} else {
			return m, tea.Batch(m.nodeRefreshCmd(), m.volumeRefreshCmd())
		}
	case "esc":
		if m.view == viewDetail && m.podDashboard.podRef.kind == entityPod {
			m.back()
		} else if m.query != "" {
			m.query = ""
		} else if m.view == viewDetail {
			m.back()
		}
		m.reconcileCurrentViewport("")
	case "tab":
		if m.layout().splitDetail {
			if m.focus == focusTable {
				m.focus = focusDetail
				m.syncInlineDetailViewport()
			} else {
				m.focus = focusTable
			}
		}
	case "n":
		m.view = viewNamespaces
		m.currentNode = ""
		m.currentNamespace = ""
		m.currentWorkloadKind = ""
		m.currentWorkloadName = ""
		m.resetCurrentViewport()
	case "N":
		m.view = viewNodes
		m.currentNamespace = ""
		m.currentNode = ""
		m.currentWorkloadKind = ""
		m.currentWorkloadName = ""
		m.resetCurrentViewport()
	case "w":
		m.view = viewWorkloads
		m.currentWorkloadKind = ""
		m.currentWorkloadName = ""
		m.resetCurrentViewport()
	case "p":
		m.view = viewPods
		m.currentWorkloadKind = ""
		m.currentWorkloadName = ""
		m.resetCurrentViewport()
	case "c":
		m.view = viewContainers
		m.resetCurrentViewport()
		return m, tea.Batch(m.beginCompleteFetch(), m.ensureHistoryTarget())
	case "e":
		if m.view == viewDetail && m.detailSection == detailVolumes {
			m.detailSection = detailMemory
			m.resetCurrentViewport()
			return m, m.ensureHistoryTarget()
		}
		return m, m.openSelectedDetail()
	case "v":
		return m, m.openVolumeDetail()
	case "enter":
		return m, m.enter()
	case "backspace", "h":
		m.back()
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup":
		m.move(-m.activeViewport().capacity)
	case "pgdown":
		m.move(m.activeViewport().capacity)
	case "g":
		m.activeViewport().first()
	case "G":
		m.activeViewport().last()
	case "s":
		if m.nodeTarget() != "" {
			return m, m.cycleNodeRank()
		}
		selectedKey := m.selectedEntityKey()
		m.cycleSort()
		m.reconcileCurrentViewport(selectedKey)
	}
	return m, m.ensureHistoryTarget()
}
