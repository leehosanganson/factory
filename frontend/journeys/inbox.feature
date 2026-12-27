Feature: The Inbox shows what needs me
  Nobody has to look through every project. What waits for a person comes to that person's Inbox.

  @phone
  Scenario: Answer an agent's question
    Given a computer with the code folder "shed"
    And a Factory that is ready for work
    And I am signed in
    When I open the project "shed"
    And I ask for "Paint the shed"
    And I open the Inbox
    Then "Paint the shed" needs me
    When I open "Paint the shed" from the Inbox
    Then the agent asks "Which colour do you want?"
    When I answer "Blue, please."
    Then the agent answers "I painted the shed blue."
    When I approve the result
    Then the ticket is done

  Scenario: Give a ticket to another person
    Given a Factory that is ready for work
    And I am signed in
    And the project "Garden"
    And "Sam" is on the team
    When I write the ticket "Buy paint" for "Sam"
    Then "Sam" finds "Assigned to you: Buy paint" in the Inbox
    When "Sam" opens it, comments "The shop had blue." and completes it
    Then I find "New comment on Buy paint" in the Inbox
    When I open "New comment on Buy paint" from the Inbox
    Then I read the comment "The shop had blue."
    And the ticket is done

  Scenario: Hear about finished work on my phone
    Given a computer with the code folder "shed"
    And a Factory that is ready for work
    And I am signed in
    And I have a message server of my own
    When I send the alerts to my own message server
    Then my phone gets a test alert
    When I open the project "shed"
    And I ask for "Write three ideas"
    Then my phone gets an alert about "Write three ideas"
