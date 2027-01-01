@issue-1140
Feature: Build and check on one ticket
  Background:
    Given a computer with the folder "kitchen" that Factory does not follow yet
    And a computer with two agent setups
    And I am signed in
    When I set up the folder "kitchen" in the settings
    And I press "Done"
    And I open Users
    And I add the agent "Tester"
    Then the agent "Tester" is ready
    When I open the project "kitchen"

  Scenario: Add a criterion to choose Check, start once and approve after the fix
    When I give "Write the recipe" to Claude Code and Tester
    Then I see Build, Check and Approve in order
    When I open the Board
    Then one card for "Write the recipe" names the agent working on it
    When I open the ticket "Write the recipe"
    Then the proof for the recipe says "Bread missing"
    And the proof for the recipe says "Bread in recipe.md"
    When I approve the result
    Then the ticket is done
    And the note "recipe" in the folder "kitchen" says "Bread"

  Scenario: Check a proposed note without keeping the checker's edits
    When I make the project "Garden"
    And I give "Write the recipe" to Claude Code and Tester
    Then the proof for the recipe says "Bread in the proposed note"
    When I keep the result
    Then the ticket is done
    And the note "Recipe" in "Garden" says "Bread"

  Scenario: Change a criterion after a pass and ask only Tester to check again
    When I give "Write the recipe" to Claude Code and Tester
    Then the proof for the recipe says "Bread in recipe.md"
    When I edit the recipe criterion and ask for another check
    Then the proof for the recipe says "Bread in recipe.md"
    When I approve the result
    Then the ticket is done

  @issue-1214 @phone
  Scenario: Send corrections directly to the builder after a pass
    When I give "Write the recipe" to Claude Code and Tester
    Then the proof for the recipe says "Bread in recipe.md"
    When I write "" and send the ticket back
    Then the empty comment field has focus and no work started
    When I write "Add rye to the recipe." and send the ticket back
    Then I see "Add rye to the recipe." in the discussion
    And the proof for the recipe says "Rye bread in recipe.md"
    And I see Build, Check and Approve in order

  @issue-1214 @phone
  Scenario: Send a line note without a comment after a pass
    When I give "Write the recipe" to Claude Code and Tester
    Then the proof for the recipe says "Bread in recipe.md"
    When I note "Add rye to the recipe." on the bread line
    And I write "" and send the ticket back
    Then I see "Add rye to the recipe." in the discussion
    And the proof for the recipe says "Rye bread in recipe.md"

  @issue-1226 @issue-1214 @phone
  Scenario: A new plan that does not help leaves the next move to me
    When I give "Write the recipe without bread" to Claude Code and Tester
    Then I see the recipe builder try correction 2
    And the proof for the recipe says "Correction 2"
    And the ticket explains why the new plan stopped
    And I can send the recipe back or take over
    When I send the recipe back for one more check
    Then the decision comes back to me after three checks
    When I answer "Add rye to the recipe"
    Then Claude Code starts building with my answer
    And the proof for the recipe says "Rye bread in recipe.md"

  Scenario: Answer Tester after deleting the last criterion
    When I give "Write the recipe without bread" to Claude Code and Tester
    Then the proof for the recipe says "Correction 2"
    When I remove the recipe criterion
    And I pause the compute
    And I open the ticket "Write the recipe without bread"
    And I answer "Check the title instead"
    Then Tester gets the answer as ordinary work
    And there is no line of ticket steps

  Scenario: Change the check before the builder finishes
    When I open Users
    And I add the agent "Auditor"
    Then the agent "Auditor" is ready
    When I open the project "kitchen"
    And I give "Write the recipe slowly" to Claude Code and Tester
    And I change the next check from "Tester" to "Auditor"
    And I change the next check from "Auditor" to "Skip step"
    And I change the next check from "Skip step" to "Take it myself"
    Then I am working on the ticket myself
    When I complete my own work
    Then the ticket is done

  Scenario: Skip Check and approve just the builder's folder change
    When I give "Write the recipe slowly" to Claude Code and Tester
    And I change the next check from "Tester" to "Skip step"
    Then I can approve without sending the recipe back
    When I approve the result
    Then the ticket is done
    And the note "recipe" in the folder "kitchen" says "Toast"

  Scenario: Take the queued check after the build and complete the ticket
    When I give "Write the recipe slowly" to Claude Code and Tester
    Then I see Build, Check and Approve in order
    When I open the Board
    And I wait for the recipe build to start
    And I pause the compute
    And I open the ticket "Write the recipe slowly"
    Then Tester has the next turn
    When I change the next check from "Tester" to "Take it myself"
    Then I am working on the ticket myself
    And the ticket is with "Admin"
    When I move my check to Todo and then to Backlog
    And I bring my check back to Todo
    And I open the ticket "Write the recipe slowly"
    Then the ticket is with "Admin"
    When I complete my own work
    Then the ticket is done

  Scenario: The Board keeps the running builder when I try to change the agent
    When I give "Write the recipe slowly" to Claude Code and Tester
    Then I see Build, Check and Approve in order
    When I open the Board
    And I try to assign "Write the recipe slowly" to Tester during the build
    Then the Board keeps Claude Code and says the step is running

  Scenario: A connected agent cannot clear a step or its reviewer for me
    When I connect my own agent "Writer"
    And I open the project "kitchen"
    And I give "Write the recipe slowly" to Claude Code and Tester
    Then I see Build, Check and Approve in order
    When I open the Board
    Then my agent cannot clear the step on "Write the recipe slowly"
    And my agent cannot clear the reviewer on "Write the recipe slowly"

  Scenario: Give a queued pair to one agent as ordinary work
    When I pause the compute
    And I give "Write the recipe" to Claude Code and Tester
    And I give it to "Tester"
    Then the ticket is with "Tester"
    And there is no line of ticket steps

  Scenario: Stop the builder and send new instructions without losing Check
    When I give "Write the recipe slowly" to Claude Code and Tester
    And I stop the builder and send "Write the recipe now"
    Then the proof for the recipe says "Bread missing"

  Scenario: Give a queued pair to any agent as ordinary work
    When I pause the compute
    And I give "Write the recipe" to Claude Code and Tester
    And I give it to "Any agent"
    Then the ticket is with "Any agent"
    And there is no line of ticket steps

  Scenario: Skip both queued steps and leave the ticket in Todo
    When I pause the compute
    And I give "Write the recipe" to Claude Code and Tester
    And I change the next check from "Tester" to "Skip step"
    And I choose "Skip step" for the queued build
    Then the ticket is ready to start in Todo
    And there is no line of ticket steps

  Scenario: Take both queued steps and finish the work myself
    When I pause the compute
    And I give "Write the recipe" to Claude Code and Tester
    And I change the next check from "Tester" to "Take it myself"
    And I choose "Take it myself" for the queued build
    Then I am working on the ticket myself
    When I complete my own work
    Then the ticket is done

  Scenario: Take the queued build first and leave the check to an agent
    When I pause the compute
    And I give "Write the recipe" to Claude Code and Tester
    And I choose "Take it myself" for the queued build
    Then I am working on the ticket myself
    When I complete my own work
    Then the ticket is done

  Scenario: Skip the queued build first and take the check
    When I pause the compute
    And I give "Write the recipe" to Claude Code and Tester
    And I choose "Skip step" for the queued build
    Then Tester has the next turn
    When I change the next check from "Tester" to "Take it myself"
    Then I am working on the ticket myself
    When I complete my own work
    Then the ticket is done

  Scenario: Stop and restart only the checker after skipping the build
    When I pause the compute
    And I give "Write the recipe" to Claude Code and Tester
    And I choose "Skip step" for the queued build
    Then Tester has the next turn
    When I stop the queued agent
    Then I can start the ticket again
    When I start the stopped agent again
    Then Tester has the next turn
    When I change the next check from "Tester" to "Skip step"
    Then the ticket is ready to start in Todo
    And the ticket is with "Admin"
    When I complete my own work
    Then the ticket is done

  Scenario: A standalone checker remembers its question in a clean copy
    When I pause the compute
    And I give "Write the recipe" to Claude Code and Tester
    And I choose "Skip step" for the queued build
    Then Tester has the next turn
    When I resume the compute
    Then the proof for the recipe says "Bread missing"
    When I answer "Use the second option"
    Then the proof for the recipe says "Checked the second option in a clean copy"

  Scenario: Start ordinary work after a standalone check
    When I pause the compute
    And I give "Write the recipe" to Claude Code and Tester
    And I choose "Skip step" for the queued build
    Then Tester has the next turn
    When I resume the compute
    Then the proof for the recipe says "Bread missing"
    When I give it to "Claude Code"
    Then there is no line of ticket steps
    And the agent answers "I wrote the recipe."

  Scenario: Skip the check on a short ticket
    When I ask "Claude Code" to "Write three ideas"
    Then the agent answers "I wrote a note with three ideas."
    And there is no line of ticket steps
