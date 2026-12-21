package runner

import (
	"context"
	"regexp"
	"strings"

	"github.com/nektos/act/pkg/common"

	"github.com/sirupsen/logrus"
)

var commandPatternGA *regexp.Regexp
var commandPatternADO *regexp.Regexp

func init() {
	commandPatternGA = regexp.MustCompile("^::([^ ]+)( (.+))?::([^\r\n]*)[\r\n]+$")
	commandPatternADO = regexp.MustCompile("^##\\[([^ ]+)( (.+))?]([^\r\n]*)[\r\n]+$")
}

func tryParseRawActionCommand(line string) (command string, kvPairs map[string]string, arg string, ok bool) {
	if m := commandPatternGA.FindStringSubmatch(line); m != nil {
		command = m[1]
		kvPairs = parseKeyValuePairs(m[3], ",")
		arg = m[4]
		ok = true
	} else if m := commandPatternADO.FindStringSubmatch(line); m != nil {
		command = m[1]
		kvPairs = parseKeyValuePairs(m[3], ";")
		arg = m[4]
		ok = true
	}
	return
}

func (rc *RunContext) commandHandler(ctx context.Context) common.LineHandler {
	logger := common.Logger(ctx)
	resumeCommand := ""
	return func(line string) bool {
		command, kvPairs, arg, ok := tryParseRawActionCommand(line)
		if !ok {
			return true
		}

		if resumeCommand != "" && command != resumeCommand {
			logger.WithFields(logrus.Fields{"command": "ignored", "raw": line}).Infof("  \U00002699  %s", line)
			return false
		}
		arg = unescapeCommandData(arg)
		kvPairs = unescapeKvPairs(kvPairs)
		defCommandLogger := logger.WithFields(logrus.Fields{"command": command, "kvPairs": kvPairs, "arg": arg, "raw": line})
		switch command {
		case "set-env":
			if rc.Env["ACTIONS_ALLOW_UNSECURE_COMMANDS"] != "true" {
				defCommandLogger.Errorf("The `set-env` command is disabled. Please upgrade to using Environment Files or opt into unsafe commands by setting the `ACTIONS_ALLOW_UNSECURE_COMMANDS` environment variable to `true`.")
				break
			}
			if isBlockedEnvName(kvPairs["name"]) {
				defCommandLogger.Errorf("Can't store %s output parameter using the `set-env` command.", kvPairs["name"])
				break
			}
			rc.setEnv(ctx, kvPairs, arg)
		case "set-output":
			rc.setOutput(ctx, kvPairs, arg)
		case "add-path":
			if rc.Env["ACTIONS_ALLOW_UNSECURE_COMMANDS"] != "true" {
				defCommandLogger.Errorf("The `add-path` command is disabled. Please upgrade to using Environment Files or opt into unsafe commands by setting the `ACTIONS_ALLOW_UNSECURE_COMMANDS` environment variable to `true`.")
				break
			}
			rc.addPath(ctx, arg)
		case "debug":
			if rc.stepDebugEnabled() {
				// Only the message is masked by the log formatter, so leave out the
				// unmasked arg/raw fields when promoting debug output to info level.
				logger.WithField("command", command).Infof("  \U0001F4AC  %s", line)
			} else {
				defCommandLogger.Debugf("  \U0001F4AC  %s", line)
			}
		case "warning":
			defCommandLogger.Warnf("  \U0001F6A7  %s", line)
		case "error":
			defCommandLogger.Errorf("  \U00002757  %s", line)
		case "add-mask":
			rc.AddMask(arg)
			defCommandLogger.Infof("  \U00002699  %s", "***")
		case "stop-commands":
			resumeCommand = arg
			defCommandLogger.Infof("  \U00002699  %s", line)
		case resumeCommand:
			resumeCommand = ""
			defCommandLogger.Infof("  \U00002699  %s", line)
		case "save-state":
			defCommandLogger.Infof("  \U0001f4be  %s", line)
			rc.saveState(ctx, kvPairs, arg)
		case "add-matcher":
			defCommandLogger.Infof("  \U00002753 add-matcher %s", arg)
		default:
			defCommandLogger.Infof("  \U00002753  %s", line)
		}

		return false
	}
}

// stepDebugEnabled reports whether step debug logging is turned on the same way
// GitHub Actions does it: ACTIONS_STEP_DEBUG set to "true" as a secret or a
// variable. For convenience act also honours it as an env value (--env or the
// workflow env). When it is off, ::debug:: messages are only shown with --verbose.
//
// The first non-blank value decides, checking sources in order of precedence:
// secrets, then variables, then env. So a secret set to "false" hides debug
// output even when a variable or env value is "true". Each source is looked up
// in this run context first and then in its parents, because composite actions
// run with a copy of the config that has no secrets.
func (rc *RunContext) stepDebugEnabled() bool {
	const name = "ACTIONS_STEP_DEBUG"
	sources := []func(c *RunContext, config *Config) []map[string]string{
		func(_ *RunContext, config *Config) []map[string]string { return []map[string]string{config.Secrets} },
		func(_ *RunContext, config *Config) []map[string]string { return []map[string]string{config.Vars} },
		func(c *RunContext, config *Config) []map[string]string { return []map[string]string{c.Env, config.Env} },
	}
	for _, source := range sources {
		for c := rc; c != nil; c = c.Parent {
			config := c.Config
			if config == nil {
				config = &Config{}
			}
			for _, values := range source(c, config) {
				if v := strings.TrimSpace(values[name]); v != "" {
					return strings.EqualFold(v, "true")
				}
			}
		}
	}
	return false
}

func (rc *RunContext) setEnv(ctx context.Context, kvPairs map[string]string, arg string) {
	name := kvPairs["name"]
	common.Logger(ctx).WithFields(logrus.Fields{"command": "set-env", "name": name, "arg": arg}).Infof("  \U00002699  ::set-env:: %s=%s", name, arg)
	if rc.Env == nil {
		rc.Env = make(map[string]string)
	}
	if rc.GlobalEnv == nil {
		rc.GlobalEnv = map[string]string{}
	}
	newenv := map[string]string{
		name: arg,
	}
	mergeIntoMap := mergeIntoMapCaseSensitive
	if rc.JobContainer != nil && rc.JobContainer.IsEnvironmentCaseInsensitive() {
		mergeIntoMap = mergeIntoMapCaseInsensitive
	}
	mergeIntoMap(rc.Env, newenv)
	mergeIntoMap(rc.GlobalEnv, newenv)
}
func (rc *RunContext) setOutput(ctx context.Context, kvPairs map[string]string, arg string) {
	logger := common.Logger(ctx)
	stepID := rc.CurrentStep
	outputName := kvPairs["name"]
	if outputMapping, ok := rc.OutputMappings[MappableOutput{StepID: stepID, OutputName: outputName}]; ok {
		stepID = outputMapping.StepID
		outputName = outputMapping.OutputName
	}

	result, ok := rc.StepResults[stepID]
	if !ok {
		logger.Infof("  \U00002757  no outputs used step '%s'", stepID)
		return
	}

	logger.WithFields(logrus.Fields{"command": "set-output", "name": outputName, "arg": arg}).Infof("  \U00002699  ::set-output:: %s=%s", outputName, arg)
	result.Outputs[outputName] = arg
}
func (rc *RunContext) addPath(ctx context.Context, arg string) {
	common.Logger(ctx).WithFields(logrus.Fields{"command": "add-path", "arg": arg}).Infof("  \U00002699  ::add-path:: %s", arg)
	extraPath := []string{arg}
	for _, v := range rc.ExtraPath {
		if v != arg {
			extraPath = append(extraPath, v)
		}
	}
	rc.ExtraPath = extraPath
}

func parseKeyValuePairs(kvPairs string, separator string) map[string]string {
	rtn := make(map[string]string)
	kvPairList := strings.Split(kvPairs, separator)
	for _, kvPair := range kvPairList {
		kv := strings.Split(kvPair, "=")
		if len(kv) == 2 {
			rtn[kv[0]] = kv[1]
		}
	}
	return rtn
}

// escapeCommandData is the inverse of unescapeCommandData: it encodes a value
// the way workflow commands encode their data (`%` -> `%25`, CR -> `%0D`,
// LF -> `%0A`), so the raw command line can be checked for an encoded secret.
func escapeCommandData(arg string) string {
	arg = strings.ReplaceAll(arg, "%", "%25")
	arg = strings.ReplaceAll(arg, "\r", "%0D")
	arg = strings.ReplaceAll(arg, "\n", "%0A")
	return arg
}

// escapeCommandProperty is the inverse of unescapeCommandProperty: on top of
// the data encoding it encodes `:` as `%3A` and `,` as `%2C`, the way workflow
// command property values (`::cmd key=value::`) are encoded.
func escapeCommandProperty(arg string) string {
	arg = escapeCommandData(arg)
	arg = strings.ReplaceAll(arg, ":", "%3A")
	arg = strings.ReplaceAll(arg, ",", "%2C")
	return arg
}

func unescapeCommandData(arg string) string {
	escapeMap := map[string]string{
		"%25": "%",
		"%0D": "\r",
		"%0A": "\n",
	}
	for k, v := range escapeMap {
		arg = strings.ReplaceAll(arg, k, v)
	}
	return arg
}
func unescapeCommandProperty(arg string) string {
	escapeMap := map[string]string{
		"%25": "%",
		"%0D": "\r",
		"%0A": "\n",
		"%3A": ":",
		"%2C": ",",
	}
	for k, v := range escapeMap {
		arg = strings.ReplaceAll(arg, k, v)
	}
	return arg
}
func unescapeKvPairs(kvPairs map[string]string) map[string]string {
	for k, v := range kvPairs {
		kvPairs[k] = unescapeCommandProperty(v)
	}
	return kvPairs
}

func (rc *RunContext) saveState(_ context.Context, kvPairs map[string]string, arg string) {
	stepID := rc.CurrentStep
	if stepID != "" {
		if rc.IntraActionState == nil {
			rc.IntraActionState = map[string]map[string]string{}
		}
		state, ok := rc.IntraActionState[stepID]
		if !ok {
			state = map[string]string{}
			rc.IntraActionState[stepID] = state
		}
		state[kvPairs["name"]] = arg
	}
}
