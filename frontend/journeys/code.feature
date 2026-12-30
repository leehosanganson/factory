Feature: Work on code in a folder
  Code stays in a folder on the person's own computer. An agent changes a copy, and the folder changes only when somebody
  approves.

  Scenario: Add a folder of code and put an agent's change in it
    Given a computer with the folder "recipes" that Factory does not follow yet
    And a Factory that is ready for work
    And I am signed in
    When I set up the folder "recipes" in the settings
    And I open the project "recipes"
    And I ask for "Write three ideas"
    Then the agent answers "I wrote a note with three ideas."
    And the folder "recipes" has no note "hello" yet
    When I approve the result
    Then the change is in "recipes"
    And the note "hello" in the folder "recipes" says "build a fort"

  Scenario: Take back a change that I approved
    Given a computer with the code folder "shed"
    And a Factory that is ready for work
    And I am signed in
    And an approved change in "shed"
    When I press "Undo"
    Then the change is a separate copy for "shed"
    And the folder "shed" has no note "hello" any more

  Scenario: Keep the GitHub discussion when sending a ticket back twice
    Given a Factory that is ready for work
    And I am signed in
    When I open a ticket with a GitHub correction to review
    Then I can review PR number 3 before approving
    When I send it back with "Use a shorter greeting."
    Then I can review PR number 3 before approving
    When I send it back with "Use a period."
    Then I can review PR number 3 before approving


  Scenario: Review a ticket after the project moves
    Given a Factory that is ready for work
    And I am signed in
    When I open a review that needs the latest project files
    Then I can update instead of approving
    When I choose Update on the ticket
    Then Changed says Updating instead of offering approval
    When the project checks start again
    Then Changed says Checking instead of offering approval
    When the update fails a required check
    Then I can update instead of approving
    When I choose Update on the ticket
    Then Changed says Updating instead of offering approval
    When the new checks pass
    Then I can review PR number 3 before approving
    When the project moves again as I approve
    Then I can update instead of approving

  Scenario: The project touched the same file after a stopped correction
    Given a Factory that is ready for work
    And I am signed in
    When I open a stopped correction with overlapping changes
    Then approval still targets the earlier pull request

  Scenario: Update leaves a skipped Check out of the approval path
    Given a Factory that is ready for work
    And I am signed in
    When I open a published update after skipping Check
    Then Check is still skipped and I can approve the update

  Scenario: An already current update leaves the pull request for review
    Given a Factory that is ready for work
    And I am signed in
    When I open a review that needs the latest project files
    And I choose Update on the ticket
    Then Changed says Updating instead of offering approval
    When the Worker reports the ticket is already current
    Then approval still targets the earlier pull request

  Scenario: The project moves while the Worker publishes an update
    Given a Factory that is ready for work
    And I am signed in
    When I open a review that needs the latest project files
    And I choose Update on the ticket
    Then Changed says Updating instead of offering approval
    When the project moves during publication
    Then I can update instead of approving
    When I choose Update on the ticket
    Then Changed says Updating instead of offering approval

  Scenario: No tests match my change
    Given a Factory that is ready for work
    And I am signed in
    When I open a ticket where no tests matched
    Then the check says "1 not finished"
    When I approve the result
    Then Factory asks me to confirm approval

  @phone
  Scenario Outline: The correction arrives without a manual check on <host>
    Given a Factory that is ready for work
    And I am signed in
    When I open a ticket while Factory checks the correction on "<host>"
    Then I see "<host>" being checked without a failure or a decision
    When the service confirms the correction
    Then the correction is ready for review

    Examples:
      | host   |
      | GitHub |
      | GitLab |

  @phone
  Scenario Outline: The service refuses the description update on <host>
    Given a Factory that is ready for work
    And I am signed in
    When I open a ticket where "<host>" denied the description update
    Then I see why the text did not change even though the commit arrived

    Examples:
      | host   |
      | GitHub |
      | GitLab |

  Scenario: Someone pushes another commit after Factory checks the change
    Given a Factory that is ready for work
    And I am signed in
    When I open a ticket where the pull request changed after the checks
    Then I see the current commit instead of Approve
    When I open the checks for this run
    Then I can open the commit Factory checked

  Scenario: Read a review without a check verdict on the answer
    Given a computer with the code folder "bakery"
    And a Factory that is ready for work
    And I am signed in
    When I open the project "bakery"
    And I ask for "Review the bakery site"
    Then the reply "There is no home page yet." explains why checks were skipped without a verdict

  Scenario: A broken link stays failed through an explanation until the agent fixes it
    Given a computer with the code folder "bakery"
    And a Factory that is ready for work
    And I am signed in
    When I open the project "bakery"
    And I ask for "Make a page for my bakery"
    Then the agent answers "I made the page."
    And the check says "1 failed"
    When I send it back with "Why is the link broken?"
    Then the reply "The prices page is missing." explains why checks were skipped without a verdict
    And the check says "1 failed"
    When I open the Board
    Then the Board shows a failed check on "Make a page for my bakery"
    When I open the ticket "Make a page for my bakery"
    And I send it back with "Mend the link."
    Then the agent answers "I added the page with the prices."
    And the check "Website pages and links" passed
    When I approve the result
    Then the change is in "bakery"

  Scenario: Say what to change beside a line of the result
    Given a computer with the code folder "ideas"
    And a Factory that is ready for work
    And I am signed in
    When I open the project "ideas"
    And I ask for "Write three ideas"
    Then the agent answers "I wrote a note with three ideas."
    When I note "Only the first one, please." beside "Bake bread, build a fort, read together."
    And I press "Send back with 1 note"
    Then the agent answers "I kept one idea."
    When I approve the result
    Then the change is in "ideas"

  @phone
  Scenario: See when code last changed
    Given a computer with the code folder "shed"
    And a Factory that is ready for work
    And I am signed in
    When I open the code list in Assets
    Then the time on "shed" matches the time when I open it
    When I commit a change in "shed" while the page stays open
    Then I see the new commit time without reloading
