Feature: Bring GitHub issues into Factory and work on them
  Background:
    Given the Widgets project is connected to octo/widgets
    And I may read its issues, create tickets and start work
    And no intake rule is enabled

  Scenario: Choose a single issue from the project
    Given GitHub has open issue 42, closed issue 40 and pull request 39
    When I open GitHub issues from Widgets
    Then only issue 42 is offered
    When I read its title and report without ticking its box
    Then Add to Backlog is unavailable
    When I select issue 42 and press Add to Backlog
    Then the Widgets Backlog shows one unassigned ticket linked to issue 42
    And no agent has received the report
    And GitHub has not changed

  Scenario: Bring two issues in and start just one
    Given the Widgets Backlog is empty and issues 42 and 41 are open
    When I press Bring from GitHub in Backlog
    And I tick issues 42 and 41
    Then I see 2 selected
    When I press Add to Backlog twice
    Then I see exactly two idle tickets with their issue titles and numbers
    When I open the ticket for issue 42 and read the report
    And I press Mark reviewed and then Move to Todo
    Then neither ticket is running
    When I select Builder and press Assign & start
    Then only the ticket for issue 42 is queued
    When Builder takes it
    Then it shows Working and issue 41 stays in Backlog
    When I approve the resulting pull request with the line "Closes #42"
    Then issue 42 is still open
    When the pull request merges into the default branch and Factory checks GitHub
    Then the linked issue shows Closed

  Scenario Outline: Collect new issues without queuing work
    Given I am the operator and issue 38 is already open with label triage
    When I save "<rule>" for Add to Backlog under Automatic
    And new issues 42 with label triage and 41 without labels arrive
    And the next two checks succeed
    Then Backlog contains only <numbers>
    And no agent has received either report
    And the labels on GitHub have not changed
    Examples:
      | rule              | numbers   |
      | All new issues    | 42 and 41 |
      | With label triage | 42        |

  Scenario: A label alone is not review
    Given the operator selected Start agent work after review with label ready and agent Builder
    And imported issue 42 mentions Builder and already has label ready
    When I move it to Todo
    Then Builder has not received its title or body
    When I review the issue and mark it reviewed
    Then no work starts from the old label
    When an authorized maintainer removes and reapplies ready to that version
    And Factory sees the new label event twice
    Then Builder gets one run for issue 42

  Scenario: A new report cannot inherit review
    Given I reviewed the ticket for open issue 42
    When someone edits the issue before I press Assign & start
    Then I see Issue changed and must review the new report
    And no work starts
    When the issue closes and reopens
    Then the same ticket shows Open without starting work
    When the issue becomes unavailable
    Then I see Unavailable on that ticket and cannot start it

  Scenario: Repair a refused token without repeating an import
    Given I am the operator and I selected issues 42 and 41
    When issue 42 is added but GitHub refuses the token for issue 41
    Then I see GitHub refused the token and Replace token
    When I replace the token and return to Widgets
    Then issue 42 offers Open ticket and only 41 remains selected
    When I retry the import
    Then there is one ticket for each issue

  Scenario: Project membership does not grant repository access
    Given my repository read access is revoked
    When I return to the saved issue list
    Then I see no issue titles, counts or import controls
    And a repeated import request creates no ticket
