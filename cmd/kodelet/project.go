package main

import (
	"context"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
)

const (
	projectCommandTimeout = 30 * time.Second
	projectFlagUsage      = "Start the conversation in this project (name, ID or ID prefix) and use its defaults"
)

var errProjectNewConversations = errors.New("--project applies to new conversations; omit it with --resume or --follow")

func init() {
	rootCmd.AddCommand(newProjectCommand())
}

func newProjectCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "project",
		Short: "Manage projects",
		Long: "Projects group conversations and supply defaults for new ones: a runner, a folder, a model profile and a runner profile. " +
			"Start a conversation in one with 'kodelet run --project' or 'kodelet chat --project'. Existing conversations keep their own settings.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	addRemoteAdministrationFlags(cmd)

	list := &cobra.Command{
		Use:   "list",
		Short: "List projects",
		Args:  cobra.NoArgs,
		RunE:  projectCommand(runProjectList),
	}
	show := &cobra.Command{
		Use:   "show <project>",
		Short: "Show a project by name, ID or ID prefix",
		Args:  cobra.ExactArgs(1),
		RunE:  projectCommand(runProjectShow),
	}
	create := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a project",
		Long: "Create a project. Its folder defaults to your current directory when using this machine's built-in runner. " +
			"Set --cwd to choose another folder, or to an empty value for none.",
		Args: cobra.ExactArgs(1),
		RunE: projectCommand(runProjectCreate),
	}
	addProjectSettingsFlags(create)
	create.Flags().Bool("include-conversations", false, "Add the folder's existing conversations that are in no project")
	update := &cobra.Command{
		Use:   "update <project>",
		Short: "Change a project's name or defaults",
		Long: "Change a project's name or defaults for new conversations. An empty value clears a default. " +
			"Choosing another runner clears the folder and runner profile unless you set them too.",
		Args: cobra.ExactArgs(1),
		RunE: projectCommand(runProjectUpdate),
	}
	update.Flags().String("name", "", "New name")
	addProjectSettingsFlags(update)
	remove := &cobra.Command{
		Use:   "delete <project>",
		Short: "Delete a project with its data and panels, and keep its conversations",
		Args:  cobra.ExactArgs(1),
		RunE:  projectCommand(runProjectDelete),
	}
	remove.Flags().Bool("no-confirm", false, "Skip the confirmation prompt")

	for _, command := range []*cobra.Command{list, show, create, update} {
		command.Flags().Bool("json", false, "Output in JSON format")
	}
	cmd.AddCommand(list, show, create, update, remove)
	return cmd
}

// addProjectSettingsFlags adds the defaults a project supplies. The model
// profile uses the global --profile flag.
func addProjectSettingsFlags(cmd *cobra.Command) {
	cmd.Flags().String("runner", "", "Default runner ID, ID prefix, or display name")
	cmd.Flags().String("cwd", "", "Default working directory on the runner")
	cmd.Flags().String("runner-profile", "", "Default runner environment profile")
}

func projectCommand(run func(context.Context, *cobra.Command, *chat.Client, []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		client, err := remoteAdministrationClient(cmd)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), projectCommandTimeout)
		defer cancel()
		return errors.Wrap(run(ctx, cmd, client, args), "could not complete the project command")
	}
}

func runProjectList(ctx context.Context, cmd *cobra.Command, client *chat.Client, _ []string) error {
	list, err := client.ListProjects(ctx)
	if err != nil {
		return err
	}
	if jsonOutput, _ := cmd.Flags().GetBool("json"); jsonOutput {
		return writeRunnerJSON(cmd.OutOrStdout(), map[string]any{"projects": list})
	}
	if len(list) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "No projects. Create one with 'kodelet project create <name>'.")
		return nil
	}
	output := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintln(output, "ID\tName\tConversations\tRunner\tFolder\tProfile")
	for _, project := range list {
		fmt.Fprintf(output, "%s\t%s\t%d\t%s\t%s\t%s\n",
			project.ID,
			project.Name,
			project.ConversationCount,
			project.RunnerID,
			project.CWD,
			project.Profile,
		)
	}
	return output.Flush()
}

func runProjectShow(ctx context.Context, cmd *cobra.Command, client *chat.Client, args []string) error {
	project, err := findProject(ctx, client, args[0])
	if err != nil {
		return err
	}
	return renderProject(cmd, project)
}

func runProjectCreate(ctx context.Context, cmd *cobra.Command, client *chat.Client, args []string) error {
	settings, err := projectSettingsFromFlags(ctx, cmd)
	if err != nil {
		return err
	}
	request := projects.CreateRequest{Settings: settings.Apply(projects.Settings{Name: args[0]})}
	if settings.CWD == nil && settings.RunnerID == nil {
		defaults, err := client.ChatSettingsBootstrap(ctx)
		if err != nil {
			return err
		}
		if request.CWD, err = sameHostDefaultCWD(defaults); err != nil {
			return err
		}
	}
	request.IncludeFolderConversations, _ = cmd.Flags().GetBool("include-conversations")
	project, err := client.CreateProject(ctx, request)
	if err != nil {
		return err
	}
	return renderProject(cmd, project)
}

func runProjectUpdate(ctx context.Context, cmd *cobra.Command, client *chat.Client, args []string) error {
	request, err := projectSettingsFromFlags(ctx, cmd)
	if err != nil {
		return err
	}
	if request == (projects.UpdateRequest{}) {
		return errors.New("choose what to change with --name, --runner, --cwd, --profile or --runner-profile")
	}
	project, err := findProject(ctx, client, args[0])
	if err != nil {
		return err
	}
	project, err = client.UpdateProject(ctx, project.ID, request)
	if err != nil {
		return err
	}
	return renderProject(cmd, project)
}

func runProjectDelete(ctx context.Context, cmd *cobra.Command, client *chat.Client, args []string) error {
	project, err := findProject(ctx, client, args[0])
	if err != nil {
		return err
	}
	if noConfirm, _ := cmd.Flags().GetBool("no-confirm"); !noConfirm {
		fmt.Fprintf(cmd.OutOrStdout(), "Delete project %s with its data and panels for good? Its %d conversation(s) will be kept. [y/N]: ", project.Name, project.ConversationCount)
		if !readConfirmation(cmd.InOrStdin()) {
			fmt.Fprintln(cmd.OutOrStdout(), "Deletion cancelled.")
			return nil
		}
	}
	// The prompt has no time limit, so it must not use up the request's.
	ctx, cancel := context.WithTimeout(cmd.Context(), projectCommandTimeout)
	defer cancel()
	if err := client.DeleteProject(ctx, project.ID); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Deleted project %s. Its conversations were kept.\n", project.Name)
	return nil
}

// projectSettingsFromFlags returns only the settings that were given.
func projectSettingsFromFlags(ctx context.Context, cmd *cobra.Command) (projects.UpdateRequest, error) {
	var request projects.UpdateRequest
	for name, target := range map[string]**string{
		"name":           &request.Name,
		"runner":         &request.RunnerID,
		"cwd":            &request.CWD,
		"profile":        &request.Profile,
		"runner-profile": &request.EnvironmentProfile,
	} {
		if flag := cmd.Flags().Lookup(name); flag != nil && flag.Changed {
			*target = new(strings.TrimSpace(flag.Value.String()))
		}
	}
	if request.RunnerID == nil || *request.RunnerID == "" {
		return request, nil
	}
	config := runnerQueryConfigFromFlags(cmd)
	if config.ConfigError != nil {
		return request, config.ConfigError
	}
	runners, _, err := fetchRunners(ctx, config.Server, config.AuthToken, config.HTTPClient)
	if err != nil {
		return request, err
	}
	runner, err := selectRunner(runners, *request.RunnerID)
	if err != nil {
		return request, err
	}
	request.RunnerID = &runner.ID
	return request, nil
}

// projectFromFlags returns the project named by --project, or an empty one.
func projectFromFlags(ctx context.Context, cmd *cobra.Command, client *chat.Client) (projects.Project, error) {
	if !cmd.Flags().Changed("project") {
		return projects.Project{}, nil
	}
	query, _ := cmd.Flags().GetString("project")
	return findProject(ctx, client, query)
}

func findProject(ctx context.Context, client *chat.Client, query string) (projects.Project, error) {
	list, err := client.ListProjects(ctx)
	if err != nil {
		return projects.Project{}, err
	}
	return selectProject(list, query)
}

// selectProject finds a project by ID, ID prefix or name.
func selectProject(list []projects.Project, query string) (projects.Project, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return projects.Project{}, errors.New("a project name or ID is required")
	}
	var matches []projects.Project
	for _, project := range list {
		if project.ID == query {
			return project, nil
		}
		if strings.HasPrefix(project.ID, query) || strings.EqualFold(project.Name, query) {
			matches = append(matches, project)
		}
	}
	switch len(matches) {
	case 0:
		return projects.Project{}, errors.Errorf("project %q was not found; run 'kodelet project list' to see projects", query)
	case 1:
		return matches[0], nil
	}
	details := make([]string, 0, len(matches))
	for _, project := range matches {
		details = append(details, fmt.Sprintf("%s (%s)", project.ID, project.Name))
	}
	return projects.Project{}, errors.Errorf("several projects match %q; use an ID: %s", query, strings.Join(details, ", "))
}

func renderProject(cmd *cobra.Command, project projects.Project) error {
	if jsonOutput, _ := cmd.Flags().GetBool("json"); jsonOutput {
		return writeRunnerJSON(cmd.OutOrStdout(), project)
	}
	output := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintf(output, "ID:\t%s\n", project.ID)
	fmt.Fprintf(output, "Name:\t%s\n", project.Name)
	fmt.Fprintf(output, "Conversations:\t%d\n", project.ConversationCount)
	for _, setting := range []struct{ label, value string }{
		{"Runner", project.RunnerID},
		{"Folder", project.CWD},
		{"Model profile", project.Profile},
		{"Runner profile", project.EnvironmentProfile},
	} {
		if setting.value == "" {
			setting.value = "server default"
		}
		fmt.Fprintf(output, "%s:\t%s\n", setting.label, setting.value)
	}
	fmt.Fprintf(output, "Created:\t%s\n", formatRunnerTime(project.CreatedAt))
	fmt.Fprintf(output, "Updated:\t%s\n", formatRunnerTime(project.UpdatedAt))
	return output.Flush()
}
